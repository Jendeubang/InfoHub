package batchimport

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// taskRow 是 batch_import_tasks 表的 GORM 映射。
type taskRow struct {
	ID        string    `gorm:"column:id;primaryKey"`
	TenantID  uint64    `gorm:"column:tenant_id"`
	KBID      string    `gorm:"column:kb_id"`
	Status    string    `gorm:"column:status"`
	Total     int       `gorm:"column:total"`
	Success   int       `gorm:"column:success"`
	Failed    int       `gorm:"column:failed"`
	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (taskRow) TableName() string { return "batch_import_tasks" }

// entryRow 是 batch_import_entries 表的 GORM 映射。
type entryRow struct {
	ID         int64     `gorm:"column:id;primaryKey;autoIncrement"`
	TaskID     string    `gorm:"column:task_id"`
	EntryIndex int       `gorm:"column:entry_index"`
	Name       string    `gorm:"column:name"`
	Status     string    `gorm:"column:status"`
	Error      string    `gorm:"column:error"`
	Data       []byte    `gorm:"column:data"`
	CreatedAt  time.Time `gorm:"column:created_at"`
	UpdatedAt  time.Time `gorm:"column:updated_at"`
}

func (entryRow) TableName() string { return "batch_import_entries" }

// dbPersistTask 把任务与所有条目写入/更新到 DB。
func (s *Store) dbPersistTask(ctx context.Context, t *Task, withData bool) {
	if s.db == nil || t == nil {
		return
	}
	row := taskRow{
		ID: t.ID, TenantID: t.TenantID, KBID: t.KBID,
		Status: string(t.Status), Total: t.Total, Success: t.Success,
		Failed: t.Failed, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
	s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"status", "success", "failed", "updated_at"}),
	}).Create(&row)

	for i, e := range t.Entries {
		er := entryRow{
			TaskID: t.ID, EntryIndex: i, Name: e.Name,
			Status: string(e.Status), Error: e.Error,
			CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		}
		if withData {
			er.Data = e.Data
		}
		s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "task_id"}, {Name: "entry_index"}},
			DoUpdates: clause.AssignmentColumns([]string{"status", "error", "updated_at"}),
		}).Create(&er)
	}
}

// dbLoadTask 从 DB 加载任务（含条目二进制）。
func (s *Store) dbLoadTask(ctx context.Context, id string) (*Task, bool) {
	if s.db == nil {
		return nil, false
	}
	var row taskRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return nil, false
	}
	var entryRows []entryRow
	if err := s.db.WithContext(ctx).Where("task_id = ?", id).
		Order("entry_index ASC").Find(&entryRows).Error; err != nil {
		return nil, false
	}
	entries := make([]Entry, len(entryRows))
	for i, er := range entryRows {
		entries[i] = Entry{
			Name: er.Name, Status: EntryStatus(er.Status),
			Error: er.Error, Data: er.Data,
		}
	}
	t := &Task{
		ID: row.ID, TenantID: row.TenantID, KBID: row.KBID,
		Status: TaskStatus(row.Status), Total: row.Total,
		Success: row.Success, Failed: row.Failed,
		Entries: entries, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	return t, true
}

// 确保 gorm import 被使用（Store 结构体在 store.go 中引用 *gorm.DB）。
var _ *gorm.DB
