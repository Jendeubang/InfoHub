package utils

import "testing"

func TestAuditExportSignature(t *testing.T) {
	t.Setenv("SYSTEM_SIGNING_KEY", "0123456789abcdef0123456789abcdef")
	payload := []byte("id,action\n1,chat.asked\n")
	sig, err := AuditExportSignature(payload, "operator=u1", "scope=all-tenants")
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if !VerifyAuditExport(payload, sig, "operator=u1", "scope=all-tenants") {
		t.Fatal("valid signature must verify")
	}
	if VerifyAuditExport([]byte("tampered"), sig, "operator=u1", "scope=all-tenants") {
		t.Fatal("tampered payload must fail")
	}
	if VerifyAuditExport(payload, sig, "operator=u2", "scope=all-tenants") {
		t.Fatal("metadata change must fail")
	}
}
