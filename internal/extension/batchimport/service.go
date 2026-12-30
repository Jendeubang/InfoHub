package batchimport

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/Tencent/WeKnora/internal/utils"
)

const (
	// DefaultMaxFiles 是单个 ZIP 允许导入的最大文件数。
	DefaultMaxFiles = 200
	// DefaultMaxTotalMB 是单个 ZIP 解压后所有白名单文件的总大小上限（默认收敛至 128 MB 防内存峰值 OOM）。
	DefaultMaxTotalMB = 128
	// maxConcurrentParses 限制并发解压任务数，避免多任务同时占用内存。
	maxConcurrentParses = 2
	// channelBatchImport 标识该导入通道，便于后续统计与审计。
	channelBatchImport = "batch-import"
)

var (
	ErrTaskNotFound = errors.New("batch import task not found")
	ErrNoFailed     = errors.New("no failed entries to retry")
	ErrTaskRunning  = errors.New("batch import task is already running")
)

// Service 编排 ZIP 解压、逐文件入库与 retry。
type Service struct {
	knowledge     interfaces.KnowledgeService
	store         *Store
	maxFiles      int
	maxTotalBytes int64
	parseSem      chan struct{}
}

// NewService 创建批量导入服务。限制可用环境变量覆盖：
//   - BATCH_IMPORT_MAX_FILES（默认 200）
//   - BATCH_IMPORT_MAX_TOTAL_MB（默认 128）
//
// 单文件大小直接复用全局 MAX_FILE_SIZE_MB，与单文件上传保持一致。
func NewService(knowledge interfaces.KnowledgeService, store *Store) *Service {
	return &Service{
		knowledge:     knowledge,
		store:         store,
		maxFiles:      envInt("BATCH_IMPORT_MAX_FILES", DefaultMaxFiles),
		maxTotalBytes: int64(envInt("BATCH_IMPORT_MAX_TOTAL_MB", DefaultMaxTotalMB)) * 1024 * 1024,
		parseSem:      make(chan struct{}, maxConcurrentParses),
	}
}

// MaxZIPBytes 返回上传 ZIP 本体的体积上限（含少量归档开销）。
func (s *Service) MaxZIPBytes() int64 {
	return s.maxTotalBytes + 32<<20
}

// sourceFile 是解压后、通过白名单与安全校验的单个文件。
type sourceFile struct {
	Name string // ZIP 内的相对路径，保留目录层级用于 folder_path
	Data []byte
}

// CreateTask 解析 ZIP、落任务记录并异步开始逐文件导入，返回 task_id。
func (s *Service) CreateTask(
	ctx context.Context, tenantID uint64, kbID string, zr io.ReaderAt, size int64,
) (string, error) {
	if s.parseSem != nil {
		select {
		case s.parseSem <- struct{}{}:
			defer func() { <-s.parseSem }()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	files, err := s.parseZip(zr, size)
	if err != nil {
		return "", err
	}
	entries := make([]Entry, len(files))
	items := make([]WorkItem, len(files))
	for i, f := range files {
		entries[i] = Entry{Name: f.Name, Data: f.Data}
		items[i] = WorkItem{Index: i, Name: f.Name, Data: f.Data}
	}
	taskID := s.store.Create(tenantID, kbID, entries)
	if err := s.launch(ctx, taskID, items); err != nil {
		return "", err
	}
	return taskID, nil
}

// Retry 只重试 failed 条目。任务不存在、仍在运行或没有失败条目时分别返回
// ErrTaskNotFound、ErrTaskRunning 或 ErrNoFailed。
func (s *Service) Retry(ctx context.Context, taskID string) error {
	items, err := s.store.PrepareRetry(taskID)
	if err != nil {
		return err
	}
	return s.launch(ctx, taskID, items)
}

// launch 原子地把任务切到 running 后启动后台工作协程。
func (s *Service) launch(ctx context.Context, taskID string, items []WorkItem) error {
	if !s.store.Start(taskID) {
		return ErrTaskRunning
	}
	kbID, ok := s.store.KBID(taskID)
	if !ok {
		return ErrTaskNotFound
	}
	// 解除 HTTP 请求取消的影响，但保留 caller / tenant 等 context value。
	bg := context.WithoutCancel(ctx)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Errorf(bg, "[BatchImport] worker panic recovered: task=%s panic=%v", taskID, r)
			}
			s.store.Finish(taskID)
		}()
		s.process(bg, kbID, taskID, items)
	}()
	return nil
}

// process 顺序提交工作项，逐条记录成功或失败，不因单条失败中断整批。
func (s *Service) process(ctx context.Context, kbID, taskID string, items []WorkItem) {
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		fileName := path.Base(item.Name)
		header := newInMemoryFileHeader(fileName, item.Data)
		_, err := s.knowledge.CreateKnowledgeFromFile(
			ctx, kbID, header, nil, nil, item.Name, nil, channelBatchImport, nil)
		_ = s.store.SetResult(taskID, item.Index, err)
		if err != nil {
			logger.Warnf(ctx, "[BatchImport] file failed: task=%s file=%s err=%v", taskID, item.Name, err)
		} else {
			logger.Infof(ctx, "[BatchImport] file imported: task=%s file=%s", taskID, item.Name)
		}
	}
}

// parseZip 校验并解压 ZIP：拒绝路径穿越与超大文件，跳过非白名单扩展名。
func (s *Service) parseZip(r io.ReaderAt, size int64) ([]sourceFile, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	perFile := utils.GetMaxFileSize()
	files := make([]sourceFile, 0, s.maxFiles)
	var total int64
	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		name, err := safeEntryName(entry.Name)
		if err != nil {
			return nil, err
		}
		if !utils.IsSupportedImportExtension(path.Ext(name)) {
			continue
		}
		if entry.UncompressedSize64 > uint64(perFile) {
			return nil, fmt.Errorf("file too large: %s (limit %d bytes)", name, perFile)
		}
		rc, err := entry.Open()
		if err != nil {
			return nil, fmt.Errorf("open zip entry %s: %w", name, err)
		}
		// LimitReader + 1 防御声明大小被篡改的 zip bomb。
		data, readErr := io.ReadAll(io.LimitReader(rc, perFile+1))
		closeErr := rc.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read zip entry %s: %w", name, readErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close zip entry %s: %w", name, closeErr)
		}
		if int64(len(data)) > perFile {
			return nil, fmt.Errorf("file too large: %s (limit %d bytes)", name, perFile)
		}
		if len(files) >= s.maxFiles {
			return nil, fmt.Errorf("too many files: limit is %d", s.maxFiles)
		}
		total += int64(len(data))
		if total > s.maxTotalBytes {
			return nil, fmt.Errorf("total size too large: limit is %d bytes", s.maxTotalBytes)
		}
		files = append(files, sourceFile{Name: name, Data: data})
	}
	if len(files) == 0 {
		return nil, errors.New("no supported files found in zip archive")
	}
	return files, nil
}

// safeEntryName 拒绝绝对路径、Windows 盘符、路径穿越与空名字。
// 返回的相对路径使用 '/' 分隔，可直接交给 types.SplitKnowledgeRelativePath。
func safeEntryName(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("empty zip entry name")
	}
	if strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("invalid zip entry name: %q", name)
	}
	n := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(n, "/") || path.IsAbs(n) {
		return "", fmt.Errorf("absolute path in zip entry: %q", name)
	}
	if len(n) >= 2 && n[1] == ':' {
		return "", fmt.Errorf("absolute path in zip entry: %q", name)
	}
	for _, seg := range strings.Split(n, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path traversal in zip entry: %q", name)
		}
	}
	if strings.HasSuffix(n, "/") {
		return "", fmt.Errorf("invalid zip entry name: %q", name)
	}
	base := path.Base(n)
	if base == "." || base == "/" || base == "" {
		return "", fmt.Errorf("invalid zip entry name: %q", name)
	}
	return n, nil
}

// newInMemoryFileHeader 把内存字节包装成 multipart.FileHeader，
// 让批量入口复用与单文件上传完全相同的 KnowledgeService 方法。
func newInMemoryFileHeader(filename string, data []byte) *multipart.FileHeader {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return &multipart.FileHeader{Filename: filename, Size: int64(len(data))}
	}
	if _, err := part.Write(data); err != nil {
		return &multipart.FileHeader{Filename: filename, Size: int64(len(data))}
	}
	if err := writer.Close(); err != nil {
		return &multipart.FileHeader{Filename: filename, Size: int64(len(data))}
	}
	reader := multipart.NewReader(body, writer.Boundary())
	form, err := reader.ReadForm(int64(len(data)) + 1024)
	if err != nil || form == nil {
		return &multipart.FileHeader{Filename: filename, Size: int64(len(data))}
	}
	files := form.File["file"]
	if len(files) == 0 {
		return &multipart.FileHeader{Filename: filename, Size: int64(len(data))}
	}
	return files[0]
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}
