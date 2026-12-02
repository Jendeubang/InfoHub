// Package batchimport 提供 ZIP 批量导入的任务化入口。
//
// ADR-006：纯增量扩展包，上游只在 container / router 两个注册点做最小接线。
// 任务状态保存在进程内，不引入新的数据库表或迁移；重启后任务会丢失（见末尾备注）。
package batchimport

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// TaskStatus 是批量导入任务的生命周期状态。
type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"
	TaskRunning   TaskStatus = "running"
	TaskCompleted TaskStatus = "completed"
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
// Data 只在进程内保留，供 retry 重新提交失败文件；JSON 序列化时隐藏，
// 避免把文件二进制内容暴露给查询进度的接口。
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
// 内存 map 作为热缓存；db 非空时同时持久化，支持重启恢复与跨副本查询。
type Store struct {
	mu    sync.RWMutex
	tasks map[string]*Task
	db    *gorm.DB
}

// NewStore 创建纯内存任务存储（兼容原有调用与单测）。
func NewStore() *Store {
	return NewStoreWithDB(nil)
}

// NewStoreWithDB 创建带持久化的任务存储。db 为 nil 时退化为纯内存实现。
func NewStoreWithDB(db *gorm.DB) *Store {
	return &Store{tasks: make(map[string]*Task), db: db}
}

// ensureLoaded 在内存未命中时从 DB 懒加载到热缓存。调用方必须已持有锁。
func (s *Store) ensureLoaded(id string) {
	if s.db == nil {
		return
	}
	if _, ok := s.tasks[id]; ok {
		return
	}
	if t, ok := s.dbLoadTask(context.Background(), id); ok {
		s.tasks[id] = t
	}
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
	s.mu.Lock()
	s.tasks[t.ID] = t
	s.mu.Unlock()
	if s.db != nil {
		s.dbPersistTask(context.Background(), t, true)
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

// Start 把任务标记为 running。任务已在运行或不存在时返回 false。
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
	snapshot := *t
	s.mu.Unlock()
	if s.db != nil {
		s.dbPersistTask(context.Background(), &snapshot, false)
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
	snapshot := *t
	s.mu.Unlock()
	if s.db != nil {
		s.dbPersistTask(context.Background(), &snapshot, false)
	}
	return true
}

// SetResult 记录单个条目的结果并刷新成功/失败计数。
func (s *Store) SetResult(id string, index int, err error) bool {
	s.mu.Lock()
	s.ensureLoaded(id)
	t, ok := s.tasks[id]
	if !ok || index < 0 || index >= len(t.Entries) {
		s.mu.Unlock()
		return false
	}
	if err != nil {
		t.Entries[index].Status = EntryFailed
		t.Entries[index].Error = err.Error()
	} else {
		t.Entries[index].Status = EntrySuccess
		t.Entries[index].Error = ""
	}
	recompute(t)
	t.UpdatedAt = time.Now()
	snapshot := *t
	s.mu.Unlock()
	if s.db != nil {
		s.dbPersistTask(context.Background(), &snapshot, false)
	}
	return true
}

// PrepareRetry 把 failed 条目重置为 pending 并返回它们的工作项。
// 任务不存在、仍在运行或没有失败条目时分别返回 ErrTaskNotFound、
// ErrTaskRunning 或 ErrNoFailed，便于 handler 映射正确的 HTTP 状态码。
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
	items := make([]WorkItem, 0)
	for i := range t.Entries {
		if t.Entries[i].Status != EntryFailed {
			continue
		}
		t.Entries[i].Status = EntryPending
		t.Entries[i].Error = ""
		items = append(items, WorkItem{
			Index: i,
			Name:  t.Entries[i].Name,
			Data:  t.Entries[i].Data,
		})
	}
	if len(items) == 0 {
		s.mu.Unlock()
		return nil, ErrNoFailed
	}
	recompute(t)
	t.Status = TaskPending
	t.UpdatedAt = time.Now()
	snapshot := *t
	s.mu.Unlock()
	if s.db != nil {
		s.dbPersistTask(context.Background(), &snapshot, false)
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
