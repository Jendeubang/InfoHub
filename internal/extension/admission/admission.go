// Package admission implements upload admission checks (SPEC-DG-05, T-27).
// Additive-only: independent DLQ table, optional setter hook in the upstream
// upload handler; no changes to the upload/parse pipeline itself.
package admission

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
)

const (
	FailureEncrypted  = "encrypted"
	FailureCorrupt    = "corrupt"
	FailureTooLarge   = "too_large"
	FailureDuplicate  = "duplicate"
	FailureParseError = "parse_error"
	FailureOther      = "other"

	// SPEC ERR-12: >100MB goes async instead of being rejected outright.
	AsyncThresholdBytes = 100 * 1024 * 1024
)

// CheckResult is the outcome of an admission check.
type CheckResult struct {
	Allowed      bool   `json:"allowed"`
	Async        bool   `json:"async,omitempty"`
	FailureType  string `json:"failure_type,omitempty"`
	Message      string `json:"message,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
}

// InspectFile sniffs a PDF for encryption/corruption and computes its hash.
// It reads at most sniffBytes + streams the rest for hashing (bounded memory).
func InspectFile(r io.Reader, filename string, size int64) (*CheckResult, error) {
	const sniffBytes = 64 * 1024
	buf := make([]byte, sniffBytes)
	n, err := io.ReadFull(r, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, fmt.Errorf("read file head: %w", err)
	}
	head := buf[:n]

	// Hash head + remaining stream.
	h := sha256.New()
	h.Write(head)
	written, err := io.Copy(h, r)
	if err != nil {
		return nil, fmt.Errorf("hash file: %w", err)
	}
	hash := hex.EncodeToString(h.Sum(nil))

	res := &CheckResult{Allowed: true, SHA256: hash, Async: size > AsyncThresholdBytes}
	if strings.HasSuffix(strings.ToLower(filename), ".pdf") {
		if !bytes.Contains(head, []byte("%PDF-")) {
			res.Allowed = false
			res.FailureType = FailureCorrupt
			res.Message = "文件头不是有效 PDF，可能已损坏"
			return res, nil
		}
		// Encrypted PDFs contain /Encrypt in the first KB of the trailer/catalog
		// in most cases; a deeper scan would require a PDF parser.
		if bytes.Contains(head[:min(len(head), 8192)], []byte("/Encrypt")) {
			res.Allowed = false
			res.FailureType = FailureEncrypted
			res.Message = "PDF 已加密，请提供解密版本"
			return res, nil
		}
	}
	if written > AsyncThresholdBytes {
		res.Async = true
	}
	return res, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
