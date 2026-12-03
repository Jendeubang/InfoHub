package types

import "testing"

func TestUserIsEnabled(t *testing.T) {
	cases := []struct {
		name string
		user User
		want bool
	}{
		{"nil-like empty", User{}, false},
		{"active", User{IsActive: true, Status: string(UserStatusActive)}, true},
		{"legacy active", User{IsActive: true}, true},
		{"disabled", User{IsActive: true, Status: string(UserStatusDisabled)}, false},
		{"inactive", User{IsActive: false, Status: string(UserStatusActive)}, false},
		{"pending", User{IsActive: true, Status: string(UserStatusPending)}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.user.IsEnabled(); got != tc.want {
				t.Fatalf("IsEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTenantRoleAuditorDoesNotInheritBusinessPermissions(t *testing.T) {
	auditor := TenantRoleAuditor
	if !auditor.IsValid() {
		t.Fatal("auditor must be a valid role")
	}
	if auditor.HasPermission(TenantRoleViewer) {
		t.Fatal("auditor must not inherit viewer business permissions")
	}
}
