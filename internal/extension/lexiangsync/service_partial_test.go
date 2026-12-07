package lexiangsync

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// replayWriter simulates a real adapter partial create: the entry exists
// remotely but the body write did not commit. It records successful
// CreateEntry calls so the replay assertion can prove UpdatePage was used.
type replayWriter struct {
	mu        sync.Mutex
	creates   int
	updates   int
	reads     int
	content   map[string]string
	failFirst bool
}

func (w *replayWriter) CreateEntry(_ context.Context, req *CreateEntryReq) (*WriteResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := DeterministicEntryID(req.Source.SourceType, req.Source.SourceID)
	md := NormalizeMarkdown(req.Markdown)
	if w.failFirst {
		w.failFirst = false
		// The remote page exists and even has the body, but the writer
		// cannot confirm it, so it reports a partial failure.
		w.content[id] = md
		return nil, NewPartialWriteError(id, errors.New("body write unconfirmed"))
	}
	w.creates++
	w.content[id] = md
	return &WriteResult{EntryID: id, Markdown: md, TargetHash: markdownHash(md)}, nil
}

func (w *replayWriter) UpdatePage(_ context.Context, req *UpdatePageReq) (*WriteResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.updates++
	md := NormalizeMarkdown(req.Markdown)
	w.content[req.EntryID] = md
	return &WriteResult{EntryID: req.EntryID, Markdown: md, TargetHash: markdownHash(md)}, nil
}

func (w *replayWriter) ReadPageMarkdown(_ context.Context, entryID string) (string, string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reads++
	md, ok := w.content[entryID]
	if !ok {
		return "", "", errors.New("entry not found")
	}
	return md, markdownHash(md), nil
}

func TestServicePartialCreateResumesWithUpdateOnReplay(t *testing.T) {
	store := NewMemoryStore()
	writer := &replayWriter{content: make(map[string]string), failFirst: true}
	svc := NewService(store, NewFakeSourceReader(), NewNormalizer(),
		NewStaticGate(), writer, NewMemoryAuditSink())
	svc.Stop()

	firstJob, firstState := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")
	if firstState.State != StateFailed || firstJob.ErrorCode != "WRITE_PARTIAL" {
		t.Fatalf("partial create must be failed/WRITE_PARTIAL: job=%+v state=%+v", firstJob, firstState)
	}
	if firstState.TargetEntryID == "" || firstState.SourceHash != "" {
		t.Fatalf("partial create must persist entry id but no source hash: %+v", firstState)
	}

	secondJob, secondState := enqueueAndRun(t, svc, store, SourceKBDocument, "doc-public-001", "3")
	if secondState.State != StateSynced || secondState.Result != ResultSuccess {
		t.Fatalf("replay should resume to synced: %+v", secondState)
	}
	if secondJob.Action != "resume" {
		t.Fatalf("replay action = %q, want resume", secondJob.Action)
	}
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.creates != 0 || writer.updates != 1 {
		t.Fatalf("replay must UpdatePage once and never CreateEntry: creates=%d updates=%d",
			writer.creates, writer.updates)
	}
	if writer.reads < 1 {
		t.Fatal("resume must run the readback gate before overwriting")
	}
	if secondState.TargetEntryID != firstState.TargetEntryID {
		t.Fatalf("resume changed target entry: %s -> %s", firstState.TargetEntryID, secondState.TargetEntryID)
	}
	if secondState.SourceHash == "" || secondState.TargetHash == "" {
		t.Fatalf("resume must backfill hashes: %+v", secondState)
	}
}
