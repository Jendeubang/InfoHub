// Package admission 实现上传准入检查（SPEC-DG-05，T-27）。
// 纯增量实现：独立的 DLQ 表、上游上传处理器中的可选 setter hook，
// 不改动上传/解析流程本身。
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

	// ERR-12：超过 100MB 转为异步处理，而不是直接拒绝。
	AsyncThresholdBytes = 100 * 1024 * 1024
)

// CheckResult 是准入检查的结果。
type CheckResult struct {
	Allowed      bool   `json:"allowed"`
	Async        bool   `json:"async,omitempty"`
	FailureType  string `json:"failure_type,omitempty"`
	Message      string `json:"message,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
}

// InspectFile 嗅探 PDF 是否加密/损坏，并计算其哈希。
// 最多读取 sniffBytes 字节，其余流式读入用于哈希（内存有界）。
func InspectFile(r io.Reader, filename string, size int64) (*CheckResult, error) {
	const sniffBytes = 64 * 1024
	buf := make([]byte, sniffBytes)
	n, err := io.ReadFull(r, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, fmt.Errorf("read file head: %w", err)
	}
	head := buf[:n]

	// 对文件头 + 剩余流做哈希。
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
		// 加密 PDF 通常在 trailer/catalog 的前 1KB 内包含 /Encrypt，
		// 更深入的扫描需要完整的 PDF 解析器。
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
