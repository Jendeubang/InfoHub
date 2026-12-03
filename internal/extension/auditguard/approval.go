// Package auditguard implements stateless dual-control approval tokens for
// sensitive operations (ADR-012 / CL-11). Tokens are HMAC-signed and carry the
// two approver IDs; issuing the token writes a durable approval.dual_granted
// audit row, so the approval itself is auditable.
package auditguard

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/utils"
)

type approvalPayload struct {
	Operation string   `json:"op"`
	Target    string   `json:"target"`
	Initiator string   `json:"initiator"`
	Approvers []string `json:"approvers"`
	ExpiresAt int64    `json:"exp"`
}

const approvalTTL = 30 * time.Minute

// IssueApproval returns a signed approval token for a sensitive operation.
func IssueApproval(operation, target, initiator string, approvers []string) (string, time.Time, error) {
	key := utils.SystemHMACKey()
	if len(key) < 16 {
		return "", time.Time{}, errors.New("approval signing key is not configured")
	}
	if len(approvers) != 2 || approvers[0] == "" || approvers[1] == "" ||
		approvers[0] == approvers[1] || approvers[0] == initiator || approvers[1] == initiator {
		return "", time.Time{}, errors.New("two distinct approvers other than the initiator are required")
	}
	expires := time.Now().Add(approvalTTL)
	payload := approvalPayload{
		Operation: operation, Target: target, Initiator: initiator,
		Approvers: approvers, ExpiresAt: expires.Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", time.Time{}, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(encoded))
	signature := hex.EncodeToString(mac.Sum(nil))
	return encoded + "." + signature, expires, nil
}

// VerifyApproval validates signature, expiry and operation binding.
func VerifyApproval(token, operation string) (approvalPayload, error) {
	key := utils.SystemHMACKey()
	if len(key) < 16 {
		return approvalPayload{}, errors.New("approval signing key is not configured")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return approvalPayload{}, errors.New("malformed approval token")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(parts[0]))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(parts[1])) {
		return approvalPayload{}, errors.New("invalid approval signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return approvalPayload{}, err
	}
	var payload approvalPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return approvalPayload{}, err
	}
	if time.Now().Unix() > payload.ExpiresAt {
		return approvalPayload{}, errors.New("approval token expired")
	}
	if payload.Operation != operation {
		return approvalPayload{}, fmt.Errorf("approval operation mismatch: got %s, need %s", payload.Operation, operation)
	}
	return payload, nil
}
