package auditguard

import "testing"

func TestIssueAndVerifyApproval(t *testing.T) {
	t.Setenv("SYSTEM_SIGNING_KEY", "0123456789abcdef0123456789abcdef")
	token, _, err := IssueApproval("audit.export", "all-tenants", "admin-1", []string{"reviewer-1", "reviewer-2"})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	payload, err := VerifyApproval(token, "audit.export")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if payload.Initiator != "admin-1" || len(payload.Approvers) != 2 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if _, err := VerifyApproval(token, "system.user.status"); err == nil {
		t.Fatal("operation mismatch must fail")
	}
	last := token[len(token)-1]
	replacement := byte('0')
	if last == '0' {
		replacement = '1'
	}
	tampered := token[:len(token)-1] + string(replacement)
	if _, err := VerifyApproval(tampered, "audit.export"); err == nil {
		t.Fatal("tampered token must fail")
	}
}

func TestIssueApprovalRejectsInvalidApprovers(t *testing.T) {
	t.Setenv("SYSTEM_SIGNING_KEY", "0123456789abcdef0123456789abcdef")
	cases := [][]string{
		{"reviewer-1", "reviewer-1"},
		{"admin-1", "reviewer-2"},
		{"reviewer-1", ""},
	}
	for _, approvers := range cases {
		if _, _, err := IssueApproval("audit.export", "all", "admin-1", approvers); err == nil {
			t.Fatalf("expected error for approvers %v", approvers)
		}
	}
	if op := OperationFor("GET", "/api/v1/system/admin/audit-log/all/export"); op != "audit.export" {
		t.Fatalf("unexpected operation mapping: %s", op)
	}
}
