// Package batchimport 提供 ZIP 批量导入的任务化入口。
package batchimport

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ErrKBNotFound 目标知识库不存在或不归属当前租户。
var ErrKBNotFound = errors.New("knowledge base not found or access denied")

// TaskStatus 是批量导入任务的生命周期状态。
type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"
	TaskRunning   TaskStatus = "running"
	TaskCompleted TaskStatus = "completed"

	defaultMaxCachedTasks = 64
)

// EntryStatus 是 ZIP 中单个文件在任务里的状态。
type EntryStatus string

const (
	EntryPending EntryStatus = "pending"
	EntrySuccess EntryStatus = "success"
	EntryFailed  EntryStatus = "failed"
)

// Entry 描述 ZIP 中的一个待导入文件。
//
// Data 在文件导入成功后会被立即释放（设为 nil），仅对失败文件保留以便 retry；
// JSON 序列化时隐藏，避免把文件二进制内容暴露给查询进度的接口。
type Entry struct {
	Name   string      `json:"name"`
	Status EntryStatus `json:"status"`
	Error  string      `json:"error,omitempty"`
	Data   []byte      `json:"-"`
}

// Task 是一次批量导入的可查询快照。
type Task struct {
	ID        string     `json:"task_id"`
	TenantID  uint64     `json:"-"`
	KBID      string     `json:"kb_id"`
	Status    TaskStatus `json:"status"`
	Total     int        `json:"total"`
	Success   int        `json:"success"`
	Failed    int        `json:"failed"`
	Entries   []Entry    `json:"entries"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// WorkItem 是 service 实际提交给 KnowledgeService 的一个工作单元。
type WorkItem struct {
	Index int
	Name  string
	Data  []byte
}

// Store 是并发安全的任务存储。
// 内存 map 仅作为有界热缓存；db 非空时持久化元数据与待重试条目，支持重启恢复与跨副本查询。
type Store struct {
	mu             sync.RWMutex
	tasks          map[string]*Task
	order          []string
	maxCachedTasks int
	db             *gorm.DB
}

// NewStore 创建纯内存任务存储（兼容原有调用与单测）。
func NewStore() *Store {
	return NewStoreWithDB(nil)
}

// NewStoreWithDB 创建带持久化的任务存储。db 为 nil 时退化为纯内存实现。
func NewStoreWithDB(db *gorm.DB) *Store {
	s := &Store{
		tasks:          make(map[string]*Task),
		maxCachedTasks: defaultMaxCachedTasks,
		db:             db,
	}
	if db != nil {
		s.dbRecoverStaleRunning()
	}
	return s
}

// ensureLoaded 在内存未命中时从 DB 懒加载轻量元数据到热缓存（不加载大体积 BYTEA）。调用方必须已持有锁。
func (s *Store) ensureLoaded(id string) {
	if s.db == nil {
		return
	}
	if _, ok := s.tasks[id]; ok {
		return
	}
	if t, ok := s.dbLoadTaskMeta(context.Background(), id); ok {
		s.cachePutLocked(t)
	}
}

func (s *Store) cachePutLocked(t *Task) {
	if _, exists := s.tasks[t.ID]; !exists {
		s.order = append(s.order, t.ID)
	}
	s.tasks[t.ID] = t
	s.evictCompletedLocked()
}

// evictCompletedLocked 超过热缓存上限时淘汰最早已完成的任务，防止长跑服务内存泄漏。
func (s *Store) evictCompletedLocked() {
	if s.maxCachedTasks <= 0 || len(s.tasks) <= s.maxCachedTasks {
		return
	}
	kept := make([]string, 0, len(s.order))
	for _, id := range s.order {
		t := s.tasks[id]
		if len(s.tasks) > s.maxCachedTasks && t != nil && t.Status == TaskCompleted {
			delete(s.tasks, id)
			continue
		}
		if t != nil {
			kept = append(kept, id)
		}
	}
	s.order = kept
}

// Create 新建任务并返回 task_id。传入的 Entry 会被复制，Status/Error 被重置。
func (s *Store) Create(tenantID uint64, kbID string, files []Entry) string {
	entries := make([]Entry, len(files))
	copy(entries, files)
	for i := range entries {
		entries[i].Status = EntryPending
		entries[i].Error = ""
	}
	now := time.Now()
	t := &Task{
		ID:        uuid.NewString(),
		TenantID:  tenantID,
		KBID:      kbID,
		Status:    TaskPending,
		Total:     len(entries),
		Entries:   entries,
		CreatedAt: now,
		UpdatedAt: now,
	}
	dbCopy := cloneTaskWithData(t)
	s.mu.Lock()
	s.cachePutLocked(t)
	s.mu.Unlock()
	if s.db != nil {
		s.dbCreateTask(dbCopy)
	}
	return t.ID
}

// Snapshot 返回任务的深拷贝；Data 不随快照返回。tenantID 用于隔离租户。
func (s *Store) Snapshot(id string, tenantID uint64) (*Task, bool) {
	s.mu.Lock()
	s.ensureLoaded(id)
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok || t.TenantID != tenantID {
		return nil, false
	}
	return snapshotTask(t), true
}

// Start 把任务标记为 running。任务已在运行、已完成或不存在时返回 false。
func (s *Store) Start(id string) bool {
	s.mu.Lock()
	s.ensureLoaded(id)
	t, ok := s.tasks[id]
	if !ok || t.Status == TaskRunning || t.Status == TaskCompleted {
		s.mu.Unlock()
		return false
	}
	t.Status = TaskRunning
	t.UpdatedAt = time.Now()
	success, failed, updatedAt := t.Success, t.Failed, t.UpdatedAt
	s.mu.Unlock()
	if s.db != nil {
		s.dbUpdateTaskStatus(id, TaskRunning, success, failed, updatedAt)
	}
	return true
}

// Finish 把任务标记为 completed。仅 running 状态可以结束。
func (s *Store) Finish(id string) bool {
	s.mu.Lock()
	s.ensureLoaded(id)
	t, ok := s.tasks[id]
	if !ok || t.Status != TaskRunning {
		s.mu.Unlock()
		return false
	}
	t.Status = TaskCompleted
	t.UpdatedAt = time.Now()
	// 若全部条目已成功，立即释放热缓存中的全部二进制引用。
	if t.Failed == 0 {
		for i := range t.Entries {
			t.Entries[i].Data = nil
		}
	}
	success, failed, updatedAt := t.Success, t.Failed, t.UpdatedAt
	s.evictCompletedLocked()
	s.mu.Unlock()
	if s.db != nil {
		s.dbUpdateTaskStatus(id, TaskCompleted, success, failed, updatedAt)
	}
	return true
}

// SetResult 记录单个条目的结果并刷新成功/失败计数；成功时立即释放该条目的二进制载荷防止内存驻留。
func (s *Store) SetResult(id string, index int, err error) bool {
	s.mu.Lock()
	s.ensureLoaded(id)
	t, ok := s.tasks[id]
	if !ok || index < 0 || index >= len(t.Entries) {
		s.mu.Unlock()
		return false
	}
	var entryStatus EntryStatus
	var errText string
	if err != nil {
		entryStatus = EntryFailed
		errText = err.Error()
		t.Entries[index].Status = entryStatus
		t.Entries[index].Error = errText
	} else {
		entryStatus = EntrySuccess
		t.Entries[index].Status = entryStatus
		t.Entries[index].Error = ""
		t.Entries[index].Data = nil // 导入成功后立即释放大文件内存
	}
	recompute(t)
	t.UpdatedAt = time.Now()
	success, failed, updatedAt := t.Success, t.Failed, t.UpdatedAt
	s.mu.Unlock()
	if s.db != nil {
		s.dbUpdateEntryResult(id, index, entryStatus, errText, success, failed, updatedAt)
	}
	return true
}

// PrepareRetry 把 failed 条目重置为 pending 并返回它们的工作项。
// 如热缓存因重启或淘汰缺少失败条目的二进制数据，则按需从 DB 仅加载失败条目。
func (s *Store) PrepareRetry(id string) ([]WorkItem, error) {
	s.mu.Lock()
	s.ensureLoaded(id)
	t, exists := s.tasks[id]
	if !exists {
		s.mu.Unlock()
		return nil, ErrTaskNotFound
	}
	if t.Status == TaskRunning {
		s.mu.Unlock()
		return nil, ErrTaskRunning
	}
	failedIndices := make([]int, 0)
	needDBData := make([]int, 0)
	for i := range t.Entries {
		if t.Entries[i].Status != EntryFailed {
			continue
		}
		failedIndices = append(failedIndices, i)
		if len(t.Entries[i].Data) == 0 && s.db != nil {
			needDBData = append(needDBData, i)
		}
	}
	if len(failedIndices) == 0 {
		s.mu.Unlock()
		return nil, ErrNoFailed
	}
	s.mu.Unlock()

	var loadedData map[int][]byte
	if len(needDBData) > 0 {
		loadedData = s.dbLoadEntryData(id, needDBData)
	}

	s.mu.Lock()
	t, exists = s.tasks[id]
	if !exists {
		s.mu.Unlock()
		return nil, ErrTaskNotFound
	}
	if t.Status == TaskRunning {
		s.mu.Unlock()
		return nil, ErrTaskRunning
	}
	items := make([]WorkItem, 0, len(failedIndices))
	resetIndices := make([]int, 0, len(failedIndices))
	for _, idx := range failedIndices {
		if idx < 0 || idx >= len(t.Entries) || t.Entries[idx].Status != EntryFailed {
			continue
		}
		data := t.Entries[idx].Data
		if len(data) == 0 && loadedData != nil {
			data = loadedData[idx]
			t.Entries[idx].Data = data
		}
		t.Entries[idx].Status = EntryPending
		t.Entries[idx].Error = ""
		resetIndices = append(resetIndices, idx)
		items = append(items, WorkItem{
			Index: idx,
			Name:  t.Entries[idx].Name,
			Data:  data,
		})
	}
	if len(items) == 0 {
		s.mu.Unlock()
		return nil, ErrNoFailed
	}
	recompute(t)
	t.Status = TaskPending
	t.UpdatedAt = time.Now()
	success, failed, updatedAt := t.Success, t.Failed, t.UpdatedAt
	s.mu.Unlock()

	if s.db != nil {
		s.dbResetFailedEntries(id, resetIndices, success, failed, updatedAt)
	}
	return items, nil
}

// KBID 返回任务所属的知识库 ID。
func (s *Store) KBID(id string) (string, bool) {
	s.mu.Lock()
	s.ensureLoaded(id)
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return "", false
	}
	return t.KBID, true
}

func recompute(t *Task) {
	var success, failed int
	for _, e := range t.Entries {
		switch e.Status {
		case EntrySuccess:
			success++
		case EntryFailed:
			failed++
		}
	}
	t.Success, t.Failed = success, failed
}

func snapshotTask(t *Task) *Task {
	cp := *t
	cp.Entries = make([]Entry, len(t.Entries))
	for i, e := range t.Entries {
		cp.Entries[i] = Entry{Name: e.Name, Status: e.Status, Error: e.Error}
	}
	return &cp
}

func cloneTaskWithData(t *Task) *Task {
	cp := *t
	cp.Entries = make([]Entry, len(t.Entries))
	for i, e := range t.Entries {
		cp.Entries[i] = Entry{
			Name: e.Name, Status: e.Status, Error: e.Error,
			Data: append([]byte(nil), e.Data...),
		}
	}
	return &cp
}
