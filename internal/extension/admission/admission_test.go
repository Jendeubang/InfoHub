package admission

import (
	"bytes"
	"strings"
	"testing"
)

func TestInspectValidPDF(t *testing.T) {
	content := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF")
	res, err := InspectFile(bytes.NewReader(content), "test.pdf", int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Allowed {
		t.Errorf("valid pdf should be allowed: %+v", res)
	}
	if res.SHA256 == "" {
		t.Error("hash not computed")
	}
}

func TestInspectEncryptedPDF(t *testing.T) {
	content := []byte("%PDF-1.4\n1 0 obj\n<< /Encrypt 2 0 R >>\nendobj\n%%EOF")
	res, err := InspectFile(bytes.NewReader(content), "encrypted.pdf", int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Allowed || res.FailureType != FailureEncrypted {
		t.Errorf("encrypted pdf should be blocked: %+v", res)
	}
}

func TestInspectCorruptPDF(t *testing.T) {
	content := []byte("this is not a pdf at all")
	res, err := InspectFile(bytes.NewReader(content), "bad.pdf", int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Allowed || res.FailureType != FailureCorrupt {
		t.Errorf("corrupt pdf should be blocked: %+v", res)
	}
}

func TestInspectLargeFileAsync(t *testing.T) {
	content := strings.NewReader(strings.Repeat("x", 1024))
	res, err := InspectFile(content, "big.md", AsyncThresholdBytes+1)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Allowed || !res.Async {
		t.Errorf("large file should be allowed+async: %+v", res)
	}
}
