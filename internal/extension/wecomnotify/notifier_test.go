package wecomnotify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type recordedMsg struct {
	ChatID  string
	Content string
}

type fakeSender struct {
	mu   sync.Mutex
	msgs []recordedMsg
}

func (f *fakeSender) SendMarkdown(_ context.Context, chatID, markdown string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, recordedMsg{ChatID: chatID, Content: markdown})
	return nil
}

func newNotifyTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Exec(`CREATE TABLE users (id TEXT PRIMARY KEY, is_system_admin INTEGER, is_system_auditor INTEGER, is_active INTEGER, status TEXT, deleted_at DATETIME)`).Error
	_ = db.Exec(`CREATE TABLE wecom_user (id INTEGER PRIMARY KEY, tenant_id INTEGER, userid TEXT, local_user_id TEXT, status TEXT, deleted_at DATETIME)`).Error
	_ = db.Exec(`CREATE TABLE wecom_user_dept (wecom_user_id INTEGER, dept_id INTEGER)`).Error
	_ = db.Exec(`CREATE TABLE doc_lifecycle (tenant_id INTEGER, knowledge_id TEXT, doc_no TEXT, doc_version TEXT, status TEXT, owner_dept_id INTEGER, effective_to DATETIME)`).Error

	_ = db.Exec(`INSERT INTO users VALUES ('u-admin1', 1, 0, 1, 'active', NULL)`).Error
	_ = db.Exec(`INSERT INTO users VALUES ('u-admin2', 1, 0, 1, 'active', NULL)`).Error
	_ = db.Exec(`INSERT INTO users VALUES ('u-auditor', 0, 1, 1, 'active', NULL)`).Error
	_ = db.Exec(`INSERT INTO users VALUES ('u-disabled', 1, 0, 0, 'disabled', NULL)`).Error
	_ = db.Exec(`INSERT INTO users VALUES ('u-author', 0, 0, 1, 'active', NULL)`).Error

	_ = db.Exec(`INSERT INTO wecom_user VALUES (1, 10000, 'wc-admin1', 'u-admin1', 'active', NULL)`).Error
	_ = db.Exec(`INSERT INTO wecom_user VALUES (2, 10000, 'wc-admin2', 'u-admin2', 'active', NULL)`).Error
	_ = db.Exec(`INSERT INTO wecom_user VALUES (3, 10000, 'wc-auditor', 'u-auditor', 'active', NULL)`).Error
	_ = db.Exec(`INSERT INTO wecom_user VALUES (4, 10000, 'wc-disabled', 'u-disabled', 'active', NULL)`).Error
	_ = db.Exec(`INSERT INTO wecom_user VALUES (5, 10000, 'wc-author', 'u-author', 'active', NULL)`).Error

	_ = db.Exec(`INSERT INTO wecom_user_dept VALUES (1, 10)`).Error
	_ = db.Exec(`INSERT INTO wecom_user_dept VALUES (5, 10)`).Error
	return db
}

func TestDocTransitionAndDualControlNotifications(t *testing.T) {
	db := newNotifyTestDB(t)
	sender := &fakeSender{}
	svc := NewService(db, sender, "", 30)
	svc.syncDispatch = true
	ctx := context.Background()

	// 1. 提交审批：通知同部门非提交人的活跃审批人 wc-admin1（绝不通知提交人本人 wc-author）。
	dept10 := int64(10)
	svc.NotifyDocTransition(ctx, DocTransitionEvent{
		TenantID: 10000, KnowledgeID: "k-1", DocNo: "WI-QA-012", DocVersion: "A/2",
		Event: "submit_review", Status: "in_review", ActorID: "u-author", OwnerDeptID: &dept10,
	})
	if len(sender.msgs) != 1 || sender.msgs[0].ChatID != "wc-admin1" || !strings.Contains(sender.msgs[0].Content, "WI-QA-012") {
		t.Fatalf("submit_review notify wrong: %+v", sender.msgs)
	}

	// 2. 双人复核工单创建：发起人为 u-admin1，仅通知另一位活跃非审计的系统管理员 wc-admin2（排除 u-admin1 / auditor / disabled）。
	sender.msgs = nil
	svc.NotifyDualControl(ctx, DualControlEvent{
		TenantID: 10000, RequestID: "req-99", Operation: "system.password.reset",
		TargetRef: "u-author", Stage: "created", InitiatorID: "u-admin1", Reason: "员工遗忘密码",
	})
	if len(sender.msgs) != 1 || sender.msgs[0].ChatID != "wc-admin2" || !strings.Contains(sender.msgs[0].Content, "req-99") {
		t.Fatalf("dual control notify wrong: %+v", sender.msgs)
	}
}

func TestExpiryReminderDedupesSameDay(t *testing.T) {
	db := newNotifyTestDB(t)
	soon := time.Now().UTC().Add(10 * 24 * time.Hour)
	_ = db.Exec(`INSERT INTO doc_lifecycle VALUES (10000, 'k-exp-1', 'WI-PE-099', 'A/1', 'published', 10, ?)`, soon).Error

	sender := &fakeSender{}
	svc := NewService(db, sender, "", 30)
	svc.syncDispatch = true

	n1 := svc.CheckExpiringOnce(context.Background())
	n2 := svc.CheckExpiringOnce(context.Background())
	if n1 != 1 || n2 != 0 {
		t.Fatalf("expiry reminder n1=%d n2=%d want 1, 0", n1, n2)
	}
}

func TestSidecarSenderContract(t *testing.T) {
	var gotAuth string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()

	s := NewSidecarSender(srv.URL, "tok-123")
	if err := s.SendMarkdown(context.Background(), "wc-admin1", "**测试通知**"); err != nil {
		t.Fatalf("SendMarkdown failed: %v", err)
	}
	if gotAuth != "Bearer tok-123" || gotBody["chat_id"] != "wc-admin1" || gotBody["msg_type"] != "markdown" {
		t.Fatalf("unexpected sidecar request auth=%q body=%+v", gotAuth, gotBody)
	}
}
