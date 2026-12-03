package utils

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// AuditExportSignature signs an audit export file with the deployment HMAC
// key. The signature covers both the exact bytes and the watermark metadata,
// so editing either invalidates it (ADR-012 / CL-11).
//
// fields are expected as ordered "key=value" pairs, e.g.
// "operator=<id>", "time=<rfc3339>", "scope=all-tenants", "rows=42".
func AuditExportSignature(payload []byte, fields ...string) (string, error) {
	key := SystemHMACKey()
	if len(key) < 16 {
		return "", errors.New("audit export signing key is not configured")
	}
	digest := sha256.Sum256(payload)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(hex.EncodeToString(digest[:])))
	_, _ = mac.Write([]byte("\n"))
	_, _ = mac.Write([]byte(strings.Join(fields, "\n")))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// VerifyAuditExport performs a constant-time comparison of an export signature.
func VerifyAuditExport(payload []byte, signature string, fields ...string) bool {
	want, err := AuditExportSignature(payload, fields...)
	if err != nil {
		return false
	}
	return hmac.Equal([]byte(want), []byte(signature))
}
