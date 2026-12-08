package lexiangsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// AttachmentUploadReq is the write request for one attachment. Bytes are the
// raw source bytes; the adapter never re-reads them from a path.
type AttachmentUploadReq struct {
	Name          string
	Ext           string
	MIMEType      string
	SizeBytes     int64
	Bytes         []byte
	ParentEntryID string // page entry id under which a NEW file is created
	// TargetFileID is the file_id of an existing remote file. Non-empty means
	// update mode: the adapter sends file_id and uses UpdateEntryID as the
	// parent_entry_id (the file entry's own entry_id, not the page).
	TargetFileID  string
	UpdateEntryID string
}

// AttachmentUploadResult is the confirmed remote identity of one upload.
type AttachmentUploadResult struct {
	TargetFileID string // file_id / target_id returned by commit_upload
	EntryID      string // entry.id returned by commit_upload
	FileHash     string // sha256 of the raw bytes
}

// attachmentID derives a stable, composite-safe source attachment id. It is
// the (tenant, source_type, source_id, attachment_id) unique key's last leg;
// sha256 keeps arbitrary file names and resource handles safe in a varchar.
func attachmentID(ref AttachmentRef) string {
	sum := sha256.Sum256([]byte(ref.Name + "|" + ref.SourceRef))
	return hex.EncodeToString(sum[:])[:32]
}

// attachmentFileHash is the sha256 of the exact bytes uploaded. It never
// includes ids, versions, names or credentials.
func attachmentFileHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// FileHash is the exported form of attachmentFileHash, used by the adapter to
// stamp the same hash it returns to the sync layer.
func FileHash(data []byte) string { return attachmentFileHash(data) }

// SourceVerString renders the payload source version for the attachment row.
func (p *SyncPayload) SourceVerString() string {
	if p == nil {
		return ""
	}
	return FormatVersion(p.SourceVer)
}

// mimeTypeForExt maps the attachment whitelist to a MIME type used both for
// the apply_upload argument and the HTTP PUT Content-Type. Unknown extensions
// are still gated by AttachmentGate before reaching here.
func mimeTypeForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".txt":
		return "text/plain"
	case ".md":
		return "text/markdown"
	case ".pdf":
		return "application/pdf"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	default:
		return "application/octet-stream"
	}
}

// AttachmentRecord mirrors sync_attachment (PG 000157 / SQLite 000063).
type AttachmentRecord struct {
	ID            uint64
	TenantID      uint64
	KBID          string
	SourceType    SourceType
	SourceID      string
	AttachmentID  string
	Position      int
	MappingID     string
	PageKey       string
	TargetEntryID string
	TargetFileID  string
	FileName      string
	FileType      string
	FileSize      int64
	FileHash      string
	TargetHash    string
	SourceVersion string
	State         State
	Trigger       Trigger
	Result        Result
	Decision      Decision
	LastAuditID   *uint64
	LastError     string
	RetryCount    int
	AttemptCount  int
	LastSyncAt    *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
	FinishedAt    *time.Time
}

// -------------------------------- AttachmentReader -----------------------------

// FileServiceAttachmentReader reads bytes through the process FileService.
// The production FileService is catalog-wrapped, so resource:// handles are
// resolved to their physical path inside GetFile; no handle is hardcoded.
type FileServiceAttachmentReader struct {
	svc interfaces.FileService
}

var _ AttachmentReader = (*FileServiceAttachmentReader)(nil)

func NewFileServiceAttachmentReader(svc interfaces.FileService) *FileServiceAttachmentReader {
	return &FileServiceAttachmentReader{svc: svc}
}

func (r *FileServiceAttachmentReader) ReadBytes(ctx context.Context, tenantID uint64, sourceRef string) ([]byte, error) {
	if r.svc == nil {
		return nil, fmt.Errorf("%w: attachment file service unavailable", ErrUpstreamUnavailable)
	}
	sourceRef = strings.TrimSpace(sourceRef)
	if sourceRef == "" {
		return nil, fmt.Errorf("%w: empty attachment source ref", ErrFormatReject)
	}
	rc, err := r.svc.GetFile(ctx, sourceRef)
	if err != nil {
		return nil, fmt.Errorf("%w: read attachment bytes", ErrUpstreamUnavailable)
	}
	if rc == nil {
		return nil, fmt.Errorf("%w: nil attachment reader", ErrUpstreamUnavailable)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, MaxAttachmentBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: stream attachment bytes", ErrUpstreamUnavailable)
	}
	if len(data) > MaxAttachmentBytes {
		return nil, fmt.Errorf("%w: attachment exceeds %d bytes", ErrFormatReject, MaxAttachmentBytes)
	}
	return data, nil
}

// LocalAttachmentReader is the offline/test seam. It resolves a source ref to
// a local path through an injected resolver (so resource:// handles are a
// configuration concern, never a literal in code) and reads bounded bytes.
type LocalAttachmentReader struct {
	baseDir string
	resolve func(tenantID uint64, sourceRef string) (string, error)
}

var _ AttachmentReader = (*LocalAttachmentReader)(nil)

// NewLocalAttachmentReader builds a reader rooted at baseDir. With no resolver
// the source ref is interpreted as a path relative to baseDir (absolute paths
// and local:// refs are accepted as-is).
func NewLocalAttachmentReader(baseDir string) *LocalAttachmentReader {
	if strings.TrimSpace(baseDir) == "" {
		baseDir = os.TempDir()
	}
	return &LocalAttachmentReader{baseDir: baseDir}
}

// WithPathResolver installs the resource-handle -> filesystem-path resolver.
func (r *LocalAttachmentReader) WithPathResolver(fn func(tenantID uint64, sourceRef string) (string, error)) *LocalAttachmentReader {
	r.resolve = fn
	return r
}

// ResolveResourceBaseDir reports the configured local storage root. It reads
// LOCAL_STORAGE_BASE_DIR with a /data/files fallback, mirroring storageurl.
func ResolveResourceBaseDir() string {
	if base := strings.TrimSpace(os.Getenv("LOCAL_STORAGE_BASE_DIR")); base != "" {
		return base
	}
	return "/data/files"
}

func (r *LocalAttachmentReader) ReadBytes(_ context.Context, tenantID uint64, sourceRef string) ([]byte, error) {
	sourceRef = strings.TrimSpace(sourceRef)
	if sourceRef == "" {
		return nil, fmt.Errorf("%w: empty attachment source ref", ErrFormatReject)
	}
	path, err := r.path(tenantID, sourceRef)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve attachment path", ErrUpstreamUnavailable)
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, fmt.Errorf("%w: attachment not found", ErrUpstreamUnavailable)
	}
	if info.Size() > MaxAttachmentBytes {
		return nil, fmt.Errorf("%w: attachment exceeds %d bytes", ErrFormatReject, MaxAttachmentBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: read attachment bytes", ErrUpstreamUnavailable)
	}
	if len(data) > MaxAttachmentBytes {
		return nil, fmt.Errorf("%w: attachment exceeds %d bytes", ErrFormatReject, MaxAttachmentBytes)
	}
	return data, nil
}

func (r *LocalAttachmentReader) path(tenantID uint64, sourceRef string) (string, error) {
	if r.resolve != nil {
		return r.resolve(tenantID, sourceRef)
	}
	if strings.HasPrefix(sourceRef, "local:") {
		return filepath.Join(r.baseDir, strings.TrimLeft(strings.TrimPrefix(sourceRef, "local:"), "/")), nil
	}
	if filepath.IsAbs(sourceRef) {
		return filepath.Clean(sourceRef), nil
	}
	return filepath.Join(r.baseDir, filepath.FromSlash(sourceRef)), nil
}

// FuncAttachmentReader adapts a function to AttachmentReader for tests and
// narrow embeddings.
type FuncAttachmentReader func(ctx context.Context, tenantID uint64, sourceRef string) ([]byte, error)

var _ AttachmentReader = FuncAttachmentReader(nil)

func (f FuncAttachmentReader) ReadBytes(ctx context.Context, tenantID uint64, sourceRef string) ([]byte, error) {
	return f(ctx, tenantID, sourceRef)
}
