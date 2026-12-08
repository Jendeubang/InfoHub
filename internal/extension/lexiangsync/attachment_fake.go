package lexiangsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
)

// FakeAttachmentUploader is a deterministic, socket-free AttachmentUploader.
// It records every request so tests can assert create/update mode and byte
// identity without credentials or a network.
type FakeAttachmentUploader struct {
	mu        sync.Mutex
	calls     []*AttachmentUploadReq
	toolsErr  error
	uploadErr error
}

var _ AttachmentUploader = (*FakeAttachmentUploader)(nil)

func NewFakeAttachmentUploader() *FakeAttachmentUploader {
	return &FakeAttachmentUploader{}
}

// WithToolsError injects a discovery failure (e.g. ErrUpstreamUnavailable).
func (f *FakeAttachmentUploader) WithToolsError(err error) *FakeAttachmentUploader {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toolsErr = err
	return f
}

// WithUploadError injects a per-upload failure.
func (f *FakeAttachmentUploader) WithUploadError(err error) *FakeAttachmentUploader {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploadErr = err
	return f
}

func (f *FakeAttachmentUploader) EnsureTools(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.toolsErr
}

func (f *FakeAttachmentUploader) Upload(_ context.Context, req *AttachmentUploadReq) (*AttachmentUploadResult, error) {
	if req == nil || len(req.Bytes) == 0 {
		return nil, fmt.Errorf("%w: empty attachment upload request", ErrInvalidParam)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *req
	cp.Bytes = append([]byte(nil), req.Bytes...)
	f.calls = append(f.calls, &cp)
	if f.uploadErr != nil {
		return nil, f.uploadErr
	}
	hash := attachmentFileHash(req.Bytes)
	if req.TargetFileID != "" {
		return &AttachmentUploadResult{TargetFileID: req.TargetFileID,
			EntryID: req.UpdateEntryID, FileHash: hash}, nil
	}
	sum := sha256.Sum256([]byte("lx-file|" + hash + "|" + req.Name))
	return &AttachmentUploadResult{TargetFileID: "lx-file-" + hex.EncodeToString(sum[:])[:16],
		EntryID: "lx-file-entry-" + hex.EncodeToString(sum[:])[:12], FileHash: hash}, nil
}

// Calls returns a copied snapshot of all recorded upload requests.
func (f *FakeAttachmentUploader) Calls() []AttachmentUploadReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]AttachmentUploadReq, 0, len(f.calls))
	for _, req := range f.calls {
		out = append(out, *req)
	}
	return out
}

// DeterministicFileID derives a stable file id from a name and its bytes.
func DeterministicFileID(name string, data []byte) string {
	hash := attachmentFileHash(data)
	sum := sha256.Sum256([]byte("lx-file|" + hash + "|" + name))
	return "lx-file-" + hex.EncodeToString(sum[:])[:16]
}
