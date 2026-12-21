package docreview

import (
	"context"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestAssignOwnerAndRetrievalBadge(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.Exec(`CREATE TABLE wecom_department (dept_id INTEGER PRIMARY KEY, name TEXT);`)
	db.Exec(`INSERT INTO wecom_department VALUES (3, '技术开发部')`)

	ctx := context.Background()
	if err := upsertDocOwnerDB(ctx, db, 10000, "doc-1", "YeZhenBang", "叶振邦", "admin"); err != nil {
		t.Fatalf("upsert owner: %v", err)
	}

	deptID := int64(3)
	past := time.Now().Add(-24 * time.Hour)
	rows := []LifecycleRow{
		{KnowledgeID: "doc-1", Status: StatusPublished, OwnerDeptID: &deptID},
		{KnowledgeID: "doc-2", Status: StatusPublished, EffectiveTo: &past},
		{KnowledgeID: "doc-3", Status: StatusSuperseded},
	}
	h := NewHandler(&Repository{db: db})
	h.enrichLedgerRows(ctx, rows)

	if !rows[0].Retrievable || rows[0].OwnerName != "叶振邦" || rows[0].OwnerDeptName != "技术开发部" {
		t.Fatalf("unexpected active row: %+v", rows[0])
	}
	if rows[1].Retrievable || rows[1].RetrievalStatusLabel != "已自动退出检索（已过期）" {
		t.Fatalf("expected expired row marked excluded, got %+v", rows[1])
	}
	if rows[2].Retrievable || rows[2].RetrievalStatusLabel != "已自动退出检索（已被替代）" {
		t.Fatalf("expected superseded row marked excluded, got %+v", rows[2])
	}
}
