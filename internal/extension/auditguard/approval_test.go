package auditguard

import (
	"context"
	"testing"
)

func TestIssueAndVerifyApproval(t *testing.T) {
	t.Setenv("SYSTEM_SIGNING_KEY", "0123456789abcdef0123456789abcdef")
	token, _, err := IssueApproval("audit.export", "all-tenants", "admin-1", []string{"reviewer-1", "reviewer-2"})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	payload, err := VerifyApprovalForActor(token, "audit.export", "admin-1")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if payload.Initiator != "admin-1" || len(payload.Approvers) != 2 || payload.JTI == "" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if _, err := VerifyApprovalForActor(token, "audit.export", "other-admin"); err == nil {
		t.Fatal("actor mismatch must fail")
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
	// 普通租户 KB 名称编辑不再被平台双控锁死
	if op := OperationFor("PUT", "/api/v1/knowledge-bases/kb-1"); op != "" {
		t.Fatalf("normal KB edit should not require platform dual approval, got %s", op)
	}
}

func TestTwoAdminApprovalWorkflowAndSingleUseConsume(t *testing.T) {
	t.Setenv("SYSTEM_SIGNING_KEY", "0123456789abcdef0123456789abcdef")
	ctx := context.Background()
	store := NewStore(nil)

	req, err := store.CreateRequest(ctx, 10000, "audit.export", "all-tenants", "月度审计导出", "auditor-1")
	if err != nil {
		t.Fatalf("create request: %v", err)
	}
	if _, _, err := store.Approve(ctx, req.ID, "auditor-1"); err != ErrApproverIsInitiator {
		t.Fatalf("initiator self-approval must fail, got %v", err)
	}
	row1, done1, err := store.Approve(ctx, req.ID, "admin-1")
	if err != nil || done1 || row1.Status != RequestStatusPending {
		t.Fatalf("first approval unexpected: row=%+v done=%v err=%v", row1, done1, err)
	}
	if _, _, err := store.Approve(ctx, req.ID, "admin-1"); err != ErrDuplicateApprover {
		t.Fatalf("duplicate approver must fail, got %v", err)
	}
	row2, done2, err := store.Approve(ctx, req.ID, "admin-2")
	if err != nil || !done2 || row2.Status != RequestStatusApproved || row2.TokenJTI == "" {
		t.Fatalf("second approval unexpected: row=%+v done=%v err=%v", row2, done2, err)
	}

	token, _, err := IssueApprovalWithJTI(row2.TokenJTI, row2.Operation, row2.TargetRef, row2.InitiatorID, []string{row2.Approver1ID, row2.Approver2ID}, row2.ExpiresAt)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	payload, err := VerifyApprovalForActor(token, "audit.export", "auditor-1")
	if err != nil {
		t.Fatalf("verify token: %v", err)
	}
	if err := store.ConsumeTokenJTI(ctx, payload.JTI, "auditor-1"); err != nil {
		t.Fatalf("first consume must succeed: %v", err)
	}
	if err := store.ConsumeTokenJTI(ctx, payload.JTI, "auditor-1"); err != ErrTokenAlreadyConsumed {
		t.Fatalf("replay consume must fail with ErrTokenAlreadyConsumed, got %v", err)
	}
}

func TestTargetsMatchAndCleanPath(t *testing.T) {
	if op := OperationFor("POST", "/api/v1/system/admin/../admin/users/status"); op != "system.user.status" {
		t.Fatalf("expected cleaned path to match system.user.status, got %q", op)
	}
	if !targetsMatch("system.user.status", "user-a", "user-a") {
		t.Fatal("exact target should match")
	}
	if targetsMatch("system.user.status", "user-a", "user-admin") {
		t.Fatal("mismatched target (approve A, execute B) must fail")
	}
	if !targetsMatch("audit.export", "all", "all-tenants") {
		t.Fatal("audit.export alias all/all-tenants should match")
	}
}
