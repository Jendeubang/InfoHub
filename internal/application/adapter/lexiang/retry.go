package lexiang

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// RPCError carries only classifiable metadata: an HTTP status, a JSON-RPC
// code and a tool name. Remote messages and response bodies are intentionally
// excluded so an accidentally verbose upstream error cannot leak credentials
// or document text into logs, audit rows or last_error.
type RPCError struct {
	HTTPStatus int
	Code       int
	Tool       string
	kind       string
	// toolMissing is derived from -32601 / "Tool not found" at parse time.
	// The upstream text itself is discarded immediately, so no formatting
	// verb (including %+v) can leak a remote body into logs or audit rows.
	toolMissing bool
}

func (e *RPCError) Error() string {
	switch {
	case e.kind != "":
		return fmt.Sprintf("lexiang adapter: %s", e.kind)
	case e.HTTPStatus > 0:
		return fmt.Sprintf("lexiang adapter: http_status=%d tool=%s", e.HTTPStatus, e.Tool)
	default:
		return fmt.Sprintf("lexiang adapter: rpc_code=%d tool=%s", e.Code, e.Tool)
	}
}

// TransportError is a sanitized network failure. It never stores the
// underlying error: *url.Error embeds the full request URL including the
// company_from query, which must not reach logs, audit rows or last_error.
type TransportError struct {
	Timeout  bool
	Canceled bool
}

func (e *TransportError) Error() string {
	if e == nil {
		return "lexiang adapter: transport error"
	}
	switch {
	case e.Canceled:
		return "lexiang adapter: transport canceled"
	case e.Timeout:
		return "lexiang adapter: transport timeout"
	default:
		return "lexiang adapter: transport error"
	}
}

// newTransportError keeps only the two classifiable facts and discards the
// original error immediately, so no URL or query string can survive it.
func newTransportError(err error) *TransportError {
	out := &TransportError{}
	if err == nil {
		return out
	}
	out.Canceled = errors.Is(err, context.Canceled)
	out.Timeout = !out.Canceled && (errors.Is(err, context.DeadlineExceeded) || isTimeout(err))
	return out
}

func isTimeout(err error) bool {
	var netErr interface{ Timeout() bool }
	return errors.As(err, &netErr) && netErr.Timeout()
}

// Classify maps an error onto the retry policy. Network timeouts, 429, 5xx
// and internal RPC error -32603 are retryable; auth, parameter and tool-layer
// business errors are not.
func Classify(err error) (retryable bool, code string) {
	if err == nil {
		return false, ""
	}
	var transport *TransportError
	if errors.As(err, &transport) {
		switch {
		case transport.Canceled:
			return false, "CANCELED"
		case transport.Timeout:
			return true, "TIMEOUT"
		default:
			return true, "TRANSPORT"
		}
	}
	var rpc *RPCError
	if errors.As(err, &rpc) {
		switch {
		case rpc.HTTPStatus == 401 || rpc.HTTPStatus == 403:
			return false, "AUTH"
		case rpc.HTTPStatus == 400 || rpc.HTTPStatus == 404 || rpc.HTTPStatus == 422:
			return false, "PARAM"
		case rpc.HTTPStatus == 429:
			return true, "RATE_LIMIT"
		case rpc.HTTPStatus >= 500:
			return true, "REMOTE_5XX"
		case rpc.Code == -32603:
			return true, "REMOTE_INTERNAL"
		case rpc.Code == -32601 || rpc.Code == -32600:
			return false, "RPC_METHOD"
		case rpc.Code != 0:
			return false, "RPC_ERROR"
		}
	}
	if errors.Is(err, ErrCircuitOpen) {
		return false, "CIRCUIT_OPEN"
	}
	// result.isError=true means the remote accepted the call and rejected the
	// payload. Retrying cannot change that outcome.
	var toolErr *ToolError
	if errors.As(err, &toolErr) {
		if toolErr.notAllowed {
			return false, "TOOL_NOT_ALLOWED"
		}
		return false, "TOOL_ERROR"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		// A cancelled caller must never be retried; a deadline reached while
		// waiting on the remote is retryable by a fresh caller deadline.
		return errors.Is(err, context.DeadlineExceeded), "TIMEOUT"
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true, "TIMEOUT"
	}
	return true, "TRANSPORT"
}

// IsRetryable is the boolean form of Classify.
func IsRetryable(err error) bool {
	retryable, _ := Classify(err)
	return retryable
}

// ToolError is a tool-layer failure (result.isError=true). It is never
// retried: the remote side accepted the call and rejected the payload.
type ToolError struct {
	Tool string
	// notAllowed is an internal classification bit derived from an
	// "is not allowed" upstream rejection. The raw text is never stored, so
	// no formatting verb (including %+v) can expose it through Error().
	notAllowed bool
}

func (e *ToolError) Error() string {
	return fmt.Sprintf("lexiang adapter: tool business error tool=%s", e.Tool)
}

func (e *ToolError) Retryable() bool { return false }

// RetryHook runs before a scheduled retry. A hook may reconcile remote state
// (readback) and stop the loop by returning handled=true; err=nil means the
// operation is considered successful.
type RetryHook func(ctx context.Context, attempt int, lastErr error) (handled bool, err error)

// Backoff returns an exponential delay capped at max. attempt is zero based.
func Backoff(attempt int, base, max time.Duration) time.Duration {
	if attempt <= 0 {
		return base
	}
	d := float64(base) * math.Pow(2, float64(attempt))
	if d >= float64(max) || math.IsInf(d, 0) {
		return max
	}
	return time.Duration(d)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// toolNotFound reports the -32601 / "Tool not found" fallback trigger. It
// inspects the raw upstream text internally but never stores it in an error.
func toolNotFound(code int, message string) bool {
	return code == -32601 || strings.Contains(strings.ToLower(message), "tool not found")
}
