package lexiang

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/lexiangsync"
	"github.com/Tencent/WeKnora/internal/logger"
)

// Confirmed MCP business tool names (discovered via search_tools, invoked
// through the call_tool proxy for restricted lxmcp tokens).
const (
	toolApplyUpload   = "file_apply_upload"
	toolCommitUpload  = "file_commit_upload"
	toolSearchTools   = "search_tools"
	uploadTypePreSign = "PRE_SIGNED_URL"
	putLabel          = "file_upload_put"
)

// Uploader implements lexiangsync.AttachmentUploader over MCP Streamable HTTP
// plus one direct HTTP PUT to the pre-signed URL. It shares the Client's
// retry, timeout, rate-limit, circuit and sanitization policy.
type Uploader struct {
	client *Client
	cfg    *Config
}

var _ lexiangsync.AttachmentUploader = (*Uploader)(nil)

func NewUploader(cfg *Config) (*Uploader, error) {
	client, err := NewClient(cfg)
	if err != nil {
		return nil, err
	}
	return &Uploader{client: client, cfg: cfg}, nil
}

// NewUploaderFromEnv is the container seam. Fake mode yields a deterministic
// socket-free uploader; real mode requires credentials and fails fast.
func NewUploaderFromEnv() (lexiangsync.AttachmentUploader, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Mode == ModeFake {
		return lexiangsync.NewFakeAttachmentUploader(), nil
	}
	return NewUploader(cfg)
}

// EnsureTools confirms both file_apply_upload and file_commit_upload are
// discoverable. search_tools is one of the always-exposed meta tools and is
// called through CallTool so a restricted token's call_tool fallback applies.
// Any failure is 50301 and is reported without an upstream body.
func (u *Uploader) EnsureTools(ctx context.Context) error {
	var names []string
	err := u.client.WithRetry(ctx, toolSearchTools, func(ctx context.Context) error {
		result, callErr := u.client.CallTool(ctx, toolSearchTools, map[string]any{
			"query": "file apply upload commit", "limit": 20,
		})
		if callErr != nil {
			return callErr
		}
		names = result.ToolNames()
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: attachment tool discovery failed", lexiangsync.ErrUpstreamUnavailable)
	}
	hasApply, hasCommit := false, false
	for _, name := range names {
		switch name {
		case toolApplyUpload:
			hasApply = true
		case toolCommitUpload:
			hasCommit = true
		}
	}
	if !hasApply || !hasCommit {
		return fmt.Errorf("%w: attachment tools unavailable", lexiangsync.ErrUpstreamUnavailable)
	}
	return nil
}

// Upload performs the full three-step flow: apply_upload -> HTTP PUT of the
// raw bytes -> commit_upload. The pre-signed URL is never logged, stored in an
// error, or sent an Authorization header (it must not leak the MCP token).
func (u *Uploader) Upload(ctx context.Context, req *lexiangsync.AttachmentUploadReq) (*lexiangsync.AttachmentUploadResult, error) {
	if req == nil || len(req.Bytes) == 0 {
		return nil, fmt.Errorf("%w: empty attachment upload request", lexiangsync.ErrInvalidParam)
	}
	sessionID, uploadURL, err := u.apply(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := u.put(ctx, uploadURL, req.Bytes, req.MIMEType); err != nil {
		return nil, err
	}
	committed, err := u.commit(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	fileID := committed.TargetID()
	if fileID == "" {
		fileID = committed.EntryID()
	}
	entryID := committed.EntryID()
	if entryID == "" {
		entryID = fileID
	}
	if fileID == "" {
		return nil, fmt.Errorf("%w: commit returned no file id", lexiangsync.ErrUpstreamUnavailable)
	}
	return &lexiangsync.AttachmentUploadResult{
		TargetFileID: fileID, EntryID: entryID, FileHash: lexiangsync.FileHash(req.Bytes),
	}, nil
}

// apply requests the upload session. Create mode omits file_id and uses the
// page entry as parent; update mode sends file_id plus the file entry's own
// entry_id as parent_entry_id per the file_apply_upload contract.
func (u *Uploader) apply(ctx context.Context, req *lexiangsync.AttachmentUploadReq) (string, string, error) {
	mime := strings.TrimSpace(req.MIMEType)
	if mime == "" {
		mime = "application/octet-stream"
	}
	args := map[string]any{
		"name":        req.Name,
		"mime_type":   mime,
		"size":        strconv.FormatInt(req.SizeBytes, 10),
		"upload_type": uploadTypePreSign,
	}
	if strings.TrimSpace(req.Ext) != "" {
		args["extension"] = strings.TrimPrefix(strings.ToLower(req.Ext), ".")
	}
	if strings.TrimSpace(req.TargetFileID) != "" {
		args["file_id"] = req.TargetFileID
		args["parent_entry_id"] = req.UpdateEntryID
	} else {
		args["parent_entry_id"] = req.ParentEntryID
	}

	var result *ToolResult
	err := u.client.WithRetry(ctx, toolApplyUpload, func(ctx context.Context) error {
		reply, callErr := u.client.CallTool(ctx, toolApplyUpload, args)
		if callErr != nil {
			return callErr
		}
		result = reply
		return nil
	})
	if err != nil {
		return "", "", fmt.Errorf("%w: apply upload failed", lexiangsync.ErrUpstreamUnavailable)
	}
	sessionID, uploadURL := result.Session()
	sessionID = strings.TrimSpace(sessionID)
	uploadURL = strings.TrimSpace(uploadURL)
	if sessionID == "" || uploadURL == "" {
		return "", "", fmt.Errorf("%w: apply upload returned no session", lexiangsync.ErrUpstreamUnavailable)
	}
	return sessionID, uploadURL, nil
}

// put validates the pre-signed target, then PUTs the raw bytes under the
// standard retry/timeout/circuit/rate-limit policy. url/session/token never
// reach a log line or an error string.
func (u *Uploader) put(ctx context.Context, uploadURL string, data []byte, mimeType string) error {
	parsed, err := url.Parse(uploadURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("%w: invalid upload target", lexiangsync.ErrUpstreamUnavailable)
	}
	return u.client.WithRetry(ctx, putLabel, func(ctx context.Context) error {
		return u.client.putUpload(ctx, uploadURL, data, mimeType)
	})
}

// putUpload is one bounded HTTP PUT. No Authorization header is attached: a
// pre-signed URL carries its own credential and must never receive the token.
func (c *Client) putUpload(ctx context.Context, uploadURL string, data []byte, mimeType string) error {
	reqCtx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPut, uploadURL, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: build upload request", lexiangsync.ErrUpstreamUnavailable)
	}
	if mimeType != "" {
		req.Header.Set("Content-Type", mimeType)
	}
	req.ContentLength = int64(len(data))

	started := time.Now()
	resp, err := c.httpClient.Do(req)
	cost := time.Since(started).Milliseconds()
	if err != nil {
		transport := newTransportError(err)
		_, class := Classify(transport)
		logger.Warnf(ctx, "[lexiang] %s status=0 cost_ms=%d cred=%s code=%s",
			putLabel, cost, c.cfg.Fingerprint, class)
		return transport
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		rpcErr := &RPCError{HTTPStatus: resp.StatusCode, Tool: putLabel}
		_, class := Classify(rpcErr)
		logger.Warnf(ctx, "[lexiang] %s status=%d cost_ms=%d cred=%s code=%s",
			putLabel, resp.StatusCode, cost, c.cfg.Fingerprint, class)
		return rpcErr
	}
	logger.Infof(ctx, "[lexiang] %s status=%d cost_ms=%d cred=%s code=OK",
		putLabel, resp.StatusCode, cost, c.cfg.Fingerprint)
	return nil
}

// commit confirms the upload and returns the created file entry.
func (u *Uploader) commit(ctx context.Context, sessionID string) (*ToolResult, error) {
	var result *ToolResult
	err := u.client.WithRetry(ctx, toolCommitUpload, func(ctx context.Context) error {
		reply, callErr := u.client.CallTool(ctx, toolCommitUpload, map[string]any{
			"session_id": sessionID,
		})
		if callErr != nil {
			return callErr
		}
		result = reply
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: commit upload failed", lexiangsync.ErrUpstreamUnavailable)
	}
	if result == nil {
		return nil, fmt.Errorf("%w: empty commit result", lexiangsync.ErrUpstreamUnavailable)
	}
	return result, nil
}
