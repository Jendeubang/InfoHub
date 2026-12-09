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

// entryMetaRow 仅投影状态列（不读取大体积 BYTEA data），防止 GET /:task_id 轮询触发 OOM。
type entryMetaRow struct {
	TaskID     string `gorm:"column:task_id"`
	EntryIndex int    `gorm:"column:entry_index"`
	Name       string `gorm:"column:name"`
	Status     string `gorm:"column:status"`
	Error      string `gorm:"column:error"`
}

func (entryMetaRow) TableName() string { return "batch_import_entries" }

func dbDetachedCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// dbRecoverStaleRunning 启动恢复：把上次异常重启遗留的 running 任务转为 completed，
// 未执行的 pending 条目标记为 failed，便于运维重试而不永久卡死。
func (s *Store) dbRecoverStaleRunning() {
	if s.db == nil {
		return
	}
	ctx, cancel := dbDetachedCtx()
	defer cancel()
	var stale []taskRow
	if err := s.db.WithContext(ctx).Where("status = ?", string(TaskRunning)).Find(&stale).Error; err != nil || len(stale) == 0 {
		return
	}
	now := time.Now()
	for _, row := range stale {
		_ = s.db.WithContext(ctx).Model(&entryRow{}).
			Where("task_id = ? AND status = ?", row.ID, string(EntryPending)).
			Updates(map[string]interface{}{
				"status":     string(EntryFailed),
				"error":      "interrupted by server restart",
				"updated_at": now,
			}).Error
		var failedCnt int64
		_ = s.db.WithContext(ctx).Model(&entryRow{}).
			Where("task_id = ? AND status = ?", row.ID, string(EntryFailed)).
			Count(&failedCnt).Error
		_ = s.db.WithContext(ctx).Model(&taskRow{}).
			Where("id = ?", row.ID).
			Updates(map[string]interface{}{
				"status":     string(TaskCompleted),
				"failed":     int(failedCnt),
				"updated_at": now,
			}).Error
	}
}

// dbCreateTask 在创建任务时持久化任务头与初始条目（含用于重试的二进制，成功后即清理）。
func (s *Store) dbCreateTask(t *Task) {
	if s.db == nil || t == nil {
		return
	}
	ctx, cancel := dbDetachedCtx()
	defer cancel()
	row := taskRow{
		ID: t.ID, TenantID: t.TenantID, KBID: t.KBID,
		Status: string(t.Status), Total: t.Total, Success: t.Success,
		Failed: t.Failed, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
	_ = s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"status", "success", "failed", "updated_at"}),
	}).Create(&row).Error

	for i, e := range t.Entries {
		er := entryRow{
			TaskID: t.ID, EntryIndex: i, Name: e.Name,
			Status: string(e.Status), Error: e.Error, Data: e.Data,
			CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		}
		_ = s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "task_id"}, {Name: "entry_index"}},
			DoUpdates: clause.AssignmentColumns([]string{"status", "error", "data", "updated_at"}),
		}).Create(&er).Error
	}
}

// dbUpdateTaskStatus O(1) 更新任务状态与计数（不再全量重写所有条目）。
func (s *Store) dbUpdateTaskStatus(taskID string, status TaskStatus, success, failed int, updatedAt time.Time) {
	if s.db == nil {
		return
	}
	ctx, cancel := dbDetachedCtx()
	defer cancel()
	_ = s.db.WithContext(ctx).Model(&taskRow{}).Where("id = ?", taskID).Updates(map[string]interface{}{
		"status":     string(status),
		"success":    success,
		"failed":     failed,
		"updated_at": updatedAt,
	}).Error
}

// dbUpdateEntryResult O(1) 更新单条结果；成功时顺带清空 DB 中的 data BYTEA，防止表体积膨胀。
func (s *Store) dbUpdateEntryResult(
	taskID string, index int, entryStatus EntryStatus, errText string,
	success, failed int, updatedAt time.Time,
) {
	if s.db == nil {
		return
	}
	ctx, cancel := dbDetachedCtx()
	defer cancel()
	updates := map[string]interface{}{
		"status":     string(entryStatus),
		"error":      errText,
		"updated_at": updatedAt,
	}
	if entryStatus == EntrySuccess {
		updates["data"] = nil
	}
	_ = s.db.WithContext(ctx).Model(&entryRow{}).
		Where("task_id = ? AND entry_index = ?", taskID, index).
		Updates(updates).Error
	_ = s.db.WithContext(ctx).Model(&taskRow{}).Where("id = ?", taskID).Updates(map[string]interface{}{
		"success":    success,
		"failed":     failed,
		"updated_at": updatedAt,
	}).Error
}

// dbResetFailedEntries 仅将待重试的条目重置为 pending。
func (s *Store) dbResetFailedEntries(taskID string, indices []int, success, failed int, updatedAt time.Time) {
	if s.db == nil || len(indices) == 0 {
		return
	}
	ctx, cancel := dbDetachedCtx()
	defer cancel()
	_ = s.db.WithContext(ctx).Model(&entryRow{}).
		Where("task_id = ? AND entry_index IN ?", taskID, indices).
		Updates(map[string]interface{}{
			"status":     string(EntryPending),
			"error":      "",
			"updated_at": updatedAt,
		}).Error
	s.dbUpdateTaskStatus(taskID, TaskPending, success, failed, updatedAt)
}

// dbLoadTaskMeta 仅加载任务和条目的轻量元数据（不读取 BYTEA data），消除轮询 OOM。
func (s *Store) dbLoadTaskMeta(ctx context.Context, id string) (*Task, bool) {
	if s.db == nil {
		return nil, false
	}
	var row taskRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return nil, false
	}
	var metaRows []entryMetaRow
	if err := s.db.WithContext(ctx).
		Select("task_id", "entry_index", "name", "status", "error").
		Where("task_id = ?", id).
		Order("entry_index ASC").
		Find(&metaRows).Error; err != nil {
		return nil, false
	}
	entries := make([]Entry, len(metaRows))
	for i, mr := range metaRows {
		entries[i] = Entry{
			Name:   mr.Name,
			Status: EntryStatus(mr.Status),
			Error:  mr.Error,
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

// dbLoadEntryData 仅在重试时按需加载指定失败条目的二进制内容。
func (s *Store) dbLoadEntryData(taskID string, indices []int) map[int][]byte {
	out := make(map[int][]byte, len(indices))
	if s.db == nil || len(indices) == 0 {
		return out
	}
	ctx, cancel := dbDetachedCtx()
	defer cancel()
	var rows []struct {
		EntryIndex int    `gorm:"column:entry_index"`
		Data       []byte `gorm:"column:data"`
	}
	if err := s.db.WithContext(ctx).Model(&entryRow{}).
		Select("entry_index", "data").
		Where("task_id = ? AND entry_index IN ?", taskID, indices).
		Find(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		out[r.EntryIndex] = r.Data
	}
	return out
}

// ValidateKBOwnership 在解压 ZIP 前校验目标知识库是否归属当前租户（防止跨租户导入与无谓磁盘/内存开销）。
func (s *Store) ValidateKBOwnership(ctx context.Context, tenantID uint64, kbID string) error {
	if s.db == nil {
		return nil
	}
	var count int64
	if err := s.db.WithContext(ctx).Table("knowledge_bases").
		Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", kbID, tenantID).
		Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrKBNotFound
	}
	return nil
}

var _ *gorm.DB
