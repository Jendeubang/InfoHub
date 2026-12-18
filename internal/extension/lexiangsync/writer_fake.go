package lexiangsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
)

// FakeWriter records every call and returns deterministic entry IDs. It never
// opens a socket and never touches credentials.
type FakeWriter struct {
	mu sync.Mutex

	creates []*CreateEntryReq
	updates []*UpdatePageReq
	reads   []string
	folders []FakeFolderCall
	renames []FakeRenameCall
	revokes []FakeRevokeCall
	content map[string]string
}

type FakeFolderCall struct {
	SpaceID       string
	ParentEntryID string
	Name          string
	EntryID       string
}

type FakeRenameCall struct {
	EntryID string
	NewName string
}

type FakeRevokeCall struct {
	EntryID string
	Reason  string
}

var _ FolderManager = (*FakeWriter)(nil)

// NewFakeWriter creates an empty recording writer.
func NewFakeWriter() *FakeWriter {
	return &FakeWriter{content: make(map[string]string)}
}

// WriteCalls is a copied snapshot of all recorded calls.
type WriteCalls struct {
	Creates []*CreateEntryReq
	Updates []*UpdatePageReq
	Reads   []string
	Folders []FakeFolderCall
	Renames []FakeRenameCall
	Revokes []FakeRevokeCall
}

// Calls returns a snapshot safe for assertions after the worker has run.
func (w *FakeWriter) Calls() WriteCalls {
	w.mu.Lock()
	defer w.mu.Unlock()
	return WriteCalls{
		Creates: append([]*CreateEntryReq(nil), w.creates...),
		Updates: append([]*UpdatePageReq(nil), w.updates...),
		Reads:   append([]string(nil), w.reads...),
		Folders: append([]FakeFolderCall(nil), w.folders...),
		Renames: append([]FakeRenameCall(nil), w.renames...),
		Revokes: append([]FakeRevokeCall(nil), w.revokes...),
	}
}

func (w *FakeWriter) CreateFolder(_ context.Context, spaceID, parentEntryID, name string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	sum := sha256.Sum256([]byte("folder|" + spaceID + "|" + parentEntryID + "|" + name))
	id := "lx-dir-" + hex.EncodeToString(sum[:])[:12]
	w.folders = append(w.folders, FakeFolderCall{
		SpaceID: spaceID, ParentEntryID: parentEntryID, Name: name, EntryID: id,
	})
	return id, nil
}

func (w *FakeWriter) RenameEntry(_ context.Context, entryID, newName string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.renames = append(w.renames, FakeRenameCall{EntryID: entryID, NewName: newName})
	return nil
}

func (w *FakeWriter) RevokeEntry(_ context.Context, entryID, reason string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.revokes = append(w.revokes, FakeRevokeCall{EntryID: entryID, Reason: reason})
	delete(w.content, entryID)
	return nil
}

// Reset clears all recorded calls and stored content.
func (w *FakeWriter) Reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.creates = nil
	w.updates = nil
	w.reads = nil
	w.content = make(map[string]string)
}

// DeterministicEntryID derives a stable entry id from the mapping key. The
// same source_id under two source_types yields two different ids.
func DeterministicEntryID(sType SourceType, sourceID string) string {
	sum := sha256.Sum256([]byte(string(sType) + "|" + sourceID))
	return "lx-" + hex.EncodeToString(sum[:])[:16]
}

func markdownHash(markdown string) string {
	sum := sha256.Sum256([]byte(NormalizeMarkdown(markdown)))
	return hex.EncodeToString(sum[:])
}

// CreateEntry implements LexiangWriter.
func (w *FakeWriter) CreateEntry(_ context.Context, req *CreateEntryReq) (*WriteResult, error) {
	if req == nil || req.Target.MappingID == "" {
		return nil, fmt.Errorf("%w: nil create request", ErrInvalidParam)
	}
	if err := ValidateRuntimeTarget(req.Target); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	entryID := DeterministicEntryID(req.Source.SourceType, req.Source.SourceID)
	w.creates = append(w.creates, req)
	w.content[entryID] = NormalizeMarkdown(req.Markdown)
	return &WriteResult{
		EntryID:    entryID,
		Markdown:   w.content[entryID],
		TargetHash: markdownHash(w.content[entryID]),
	}, nil
}

// UpdatePage is recorded but never called by the minimal slice (WAL seam).
func (w *FakeWriter) UpdatePage(_ context.Context, req *UpdatePageReq) (*WriteResult, error) {
	if req == nil || req.EntryID == "" {
		return nil, fmt.Errorf("%w: nil update request", ErrInvalidParam)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.updates = append(w.updates, req)
	md := NormalizeMarkdown(req.Markdown)
	w.content[req.EntryID] = md
	return &WriteResult{EntryID: req.EntryID, Markdown: md, TargetHash: markdownHash(md)}, nil
}

// ReadPageMarkdown implements LexiangWriter.
func (w *FakeWriter) ReadPageMarkdown(_ context.Context, entryID string) (string, string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reads = append(w.reads, entryID)
	md, ok := w.content[entryID]
	if !ok {
		return "", "", fmt.Errorf("%w: entry %s", ErrStateNotFound, entryID)
	}
	return md, markdownHash(md), nil
}
