package lexiangsync

import (
	"context"
	"testing"
	"time"
)

func TestRuntimeModeAndFeatureFlags(t *testing.T) {
	t.Setenv(EnvSourceMode, SourceModeReal)
	t.Setenv("LEXIANG_SYNC_WRITER_MODE", ModeFake)
	mode := LoadRuntimeMode()
	if mode.SourceMode != ModeReal || mode.WriterMode != ModeFake || mode.Effective != ModeFake {
		t.Fatalf("effective must be fake unless both ends are real: %+v", mode)
	}
	flags, err := LoadFeatureFlags(mode)
	if err != nil {
		t.Fatal(err)
	}
	if !flags.WAL || !flags.Hook || !flags.Reaper || !flags.Attachment {
		t.Fatalf("all switches default to true: %+v", flags)
	}

	t.Setenv(EnvWALEnabled, "false")
	t.Setenv(EnvHookEnabled, "0")
	t.Setenv(EnvReaperEnabled, "off")
	t.Setenv(EnvAttachmentEnabled, "no")
	flags, err = LoadFeatureFlags(mode)
	if err != nil {
		t.Fatalf("fake effective mode allows switches off: %v", err)
	}
	if flags.WAL || flags.Hook || flags.Reaper || flags.Attachment {
		t.Fatalf("switches not parsed: %+v", flags)
	}

	t.Setenv("LEXIANG_SYNC_WRITER_MODE", ModeReal)
	mode = LoadRuntimeMode()
	if mode.Effective != ModeReal {
		t.Fatalf("both real must be effective real: %+v", mode)
	}
	if _, err := LoadFeatureFlags(mode); err == nil {
		t.Fatal("real mode must fail fast when a guard is disabled")
	}
	t.Setenv(EnvWALEnabled, "true")
	t.Setenv(EnvHookEnabled, "true")
	t.Setenv(EnvReaperEnabled, "true")
	t.Setenv(EnvAttachmentEnabled, "true")
	if _, err := LoadFeatureFlags(mode); err != nil {
		t.Fatalf("all guards enabled must pass: %v", err)
	}
}

type countingEnqueuer struct {
	calls int
	ids   []string
}

func (e *countingEnqueuer) Enqueue(_ context.Context, req TriggerRequest) (*TriggerResult, error) {
	e.calls++
	e.ids = append(e.ids, req.SourceID)
	return &TriggerResult{Accepted: true, JobID: "job-hook", State: StatePending}, nil
}

func TestCompletionHookDeduplicatesAndNotifies(t *testing.T) {
	ClearCompletionHooks()
	defer ClearCompletionHooks()
	enqueuer := &countingEnqueuer{}
	RegisterCompletionHook(NewCompletionHook(enqueuer))
	for i := 0; i < 3; i++ {
		NotifyKnowledgeCompleted(context.Background(), 42, "kb-hook-1")
	}
	if enqueuer.calls != 1 {
		t.Fatalf("three hook sites must dedupe to one job, got %d", enqueuer.calls)
	}
	NotifyKnowledgeCompleted(context.Background(), 42, "kb-hook-2")
	if enqueuer.calls != 2 || enqueuer.ids[1] != "kb-hook-2" {
		t.Fatalf("different knowledge ids must enqueue separately: %+v", enqueuer)
	}
}

func TestChecksumReaperEnqueuesChangedSources(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	_, err := store.UpsertPending(ctx, SourceKBDocument, "reaper-doc", "1",
		v2Target(SourceKBDocument), TriggerChecksum, "req")
	if err != nil {
		t.Fatal(err)
	}
	stored := store.states[memoryKey{SourceKBDocument, "reaper-doc"}]
	stored.State, stored.Result = StateSynced, ResultSuccess
	source := &staticSource{record: &SourceRecord{
		SourceType: SourceKBDocument, SourceID: "reaper-doc", Version: 9,
	}}
	enqueuer := &countingEnqueuer{}
	reaper := NewChecksumReaper(store, source, enqueuer)
	reaper.tick = time.Minute // first sweep runs (LastCheckedAt==nil); second sweep must be skipped within 1m
	n, err := reaper.RunOnce(ctx, 10)
	if err != nil || n != 1 || enqueuer.calls != 1 {
		t.Fatalf("reaper sweep n=%d calls=%d err=%v", n, enqueuer.calls, err)
	}
	n, err = reaper.RunOnce(ctx, 10)
	if err != nil || n != 0 {
		t.Fatalf("second sweep must honor the check stamp: n=%d err=%v", n, err)
	}
}
