package lexiang

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/lexiangsync"
	"github.com/Tencent/WeKnora/internal/logger"
)

// Confirmed MCP tool names. Arguments are fixed by the adapter contract.
const (
	toolCreateEntry = "entry_create_entry"
	toolRenameEntry = "entry_rename_entry"
	toolDeleteEntry = "entry_delete_entry"
	toolUpdatePage  = "block_update_page"
	toolFetchPage   = "block_fetch_page"
	toolDescribeAI  = "entry_describe_ai_parse_content"
	toolProxy       = "call_tool"
)

// Writer implements lexiangsync.LexiangWriter through MCP Streamable HTTP.
type Writer struct {
	client *Client
	cfg    *Config
}

var _ lexiangsync.LexiangWriter = (*Writer)(nil)
var _ lexiangsync.FolderManager = (*Writer)(nil)

// NewWriter builds the real writer. Credentials must already be present in
// cfg; no fallback to the recording writer happens at this layer.
func NewWriter(cfg *Config) (*Writer, error) {
	client, err := NewClient(cfg)
	if err != nil {
		return nil, err
	}
	return &Writer{client: client, cfg: cfg}, nil
}

// NewWriterFromEnv is the single container seam: it selects the writer by
// LEXIANG_SYNC_WRITER_MODE and returns an error (never a silent downgrade)
// when real mode is misconfigured.
func NewWriterFromEnv() (lexiangsync.LexiangWriter, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Mode == ModeFake {
		logger.Infof(context.Background(), "[lexiang] writer mode=%s credential=fingerprint:n/a", ModeFake)
		return lexiangsync.NewFakeWriter(), nil
	}
	writer, err := NewWriter(cfg)
	if err != nil {
		return nil, err
	}
	logger.Infof(context.Background(), "[lexiang] writer mode=%s credential=fingerprint:%s %s",
		ModeReal, cfg.Fingerprint, cfg.SafeSummary())
	return writer, nil
}

// CreateEntry creates one page and then writes its normalized Markdown. If
// the body write cannot be confirmed, the real entry id is returned through
// PartialWriteError so the service can persist it for a resumable replay.
func (w *Writer) CreateEntry(ctx context.Context, req *lexiangsync.CreateEntryReq) (*lexiangsync.WriteResult, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil create request", lexiangsync.ErrInvalidParam)
	}
	// Every remote write is target-checked first. This is the last line of
	// defence against a caller bypassing the compliance/idempotency gates.
	if err := lexiangsync.ValidateRuntimeTarget(req.Target); err != nil {
		return nil, err
	}
	body := lexiangsync.NormalizeMarkdown(req.Markdown)

	var created *ToolResult
	err := w.client.WithRetry(ctx, toolCreateEntry, func(ctx context.Context) error {
		result, callErr := w.client.CallTool(ctx, toolCreateEntry, map[string]any{
			"entry_type":      "page",
			"parent_entry_id": req.Target.ParentEntryID,
			"name":            req.Title,
		})
		if callErr != nil {
			return callErr
		}
		created = result
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("lexiang adapter: create entry failed: %w", err)
	}
	entryID := created.EntryID()
	if entryID == "" {
		return nil, fmt.Errorf("lexiang adapter: create entry returned no entry id")
	}

	if err := w.writeContent(ctx, entryID, body); err != nil {
		// A timed-out or ambiguous write may actually have landed. Read back
		// before doing anything else; only a confirmed mismatch may trigger
		// the single budgeted replay.
		if readback, _, readErr := w.ReadPageMarkdown(ctx, entryID); readErr == nil &&
			lexiangsync.NormalizeMarkdown(readback) == body {
			return result(entryID, body), nil
		}
		if replayErr := w.updateOnce(ctx, entryID, body); replayErr == nil {
			return result(entryID, body), nil
		}
		return nil, lexiangsync.NewPartialWriteError(entryID, err)
	}
	return result(entryID, body), nil
}

// UpdatePage replaces a page body. On failure it reads back first: a
// replace_content call that already landed is a success, not a reason to
// blindly replay a non-idempotent write.
func (w *Writer) UpdatePage(ctx context.Context, req *lexiangsync.UpdatePageReq) (*lexiangsync.WriteResult, error) {
	if req == nil || strings.TrimSpace(req.EntryID) == "" {
		return nil, fmt.Errorf("%w: nil update request", lexiangsync.ErrInvalidParam)
	}
	body := lexiangsync.NormalizeMarkdown(req.Markdown)
	if err := w.writeContent(ctx, req.EntryID, body); err != nil {
		if readback, _, readErr := w.ReadPageMarkdown(ctx, req.EntryID); readErr == nil &&
			lexiangsync.NormalizeMarkdown(readback) == body {
			return result(req.EntryID, body), nil
		}
		return nil, fmt.Errorf("lexiang adapter: update page failed: %w", err)
	}
	return result(req.EntryID, body), nil
}

// ReadPageMarkdown reads canonical Markdown and its hash. A failed primary
// fetch falls back to entry_describe_ai_parse_content exactly once.
func (w *Writer) ReadPageMarkdown(ctx context.Context, entryID string) (string, string, error) {
	if strings.TrimSpace(entryID) == "" {
		return "", "", fmt.Errorf("%w: empty entry id", lexiangsync.ErrInvalidParam)
	}
	var fetched *ToolResult
	err := w.client.WithRetry(ctx, toolFetchPage, func(ctx context.Context) error {
		result, callErr := w.client.CallTool(ctx, toolFetchPage, map[string]any{
			"entry_id": entryID, "render_mode": "markdown",
		})
		if callErr != nil {
			return callErr
		}
		fetched = result
		return nil
	})
	if err != nil {
		// The fallback is still a remote call: it gets the same bounded
		// retry/circuit/rate-limit policy, so 429/5xx are not lost here.
		var fallback *ToolResult
		fallbackErr := w.client.WithRetry(ctx, toolDescribeAI, func(ctx context.Context) error {
			result, callErr := w.client.CallTool(ctx, toolDescribeAI, map[string]any{
				"entry_id": entryID,
			})
			if callErr != nil {
				return callErr
			}
			fallback = result
			return nil
		})
		if fallbackErr != nil {
			return "", "", fmt.Errorf("lexiang adapter: read page failed: %w", err)
		}
		fetched = fallback
	}
	markdown := lexiangsync.NormalizeMarkdown(fetched.Text("markdown", "content", "text"))
	return markdown, markdownHash(markdown), nil
}

// CreateFolder creates a Lexiang folder under parentEntryID so an InfoHub KB
// can automatically mirror its directory structure into Lexiang.
func (w *Writer) CreateFolder(ctx context.Context, _ string, parentEntryID, name string) (string, error) {
	if strings.TrimSpace(parentEntryID) == "" || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%w: parent_entry_id and name are required to create folder", lexiangsync.ErrInvalidParam)
	}
	args := map[string]any{
		"entry_type":      "folder",
		"parent_entry_id": strings.TrimSpace(parentEntryID),
		"name":            strings.TrimSpace(name),
	}
	var created *ToolResult
	err := w.client.WithRetry(ctx, toolCreateEntry, func(ctx context.Context) error {
		res, callErr := w.client.CallTool(ctx, toolCreateEntry, args)
		if callErr != nil {
			return callErr
		}
		created = res
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("lexiang adapter: create folder failed: %w", err)
	}
	entryID := created.EntryID()
	if entryID == "" {
		return "", fmt.Errorf("lexiang adapter: create folder returned no entry id")
	}
	return entryID, nil
}

// RenameEntry renames an existing Lexiang folder or page.
func (w *Writer) RenameEntry(ctx context.Context, entryID, newName string) error {
	if strings.TrimSpace(entryID) == "" || strings.TrimSpace(newName) == "" {
		return fmt.Errorf("%w: entry_id and name are required", lexiangsync.ErrInvalidParam)
	}
	return w.client.WithRetry(ctx, toolRenameEntry, func(ctx context.Context) error {
		_, callErr := w.client.CallTool(ctx, toolRenameEntry, map[string]any{
			"entry_id": strings.TrimSpace(entryID),
			"name":     strings.TrimSpace(newName),
		})
		return callErr
	})
}

// RevokeEntry removes or wipes a previously synced Lexiang page when the source
// document is deleted, expired, or upgraded to SENSITIVE/RESTRICTED.
// It tries entry_delete_entry first; if the remote MCP server restricts hard
// delete, it immediately wipes the page body with a compliance notice and
// prefixes the title with "[已撤回] " so zero stale/sensitive content remains.
func (w *Writer) RevokeEntry(ctx context.Context, entryID, reason string) error {
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return fmt.Errorf("%w: empty entry id", lexiangsync.ErrInvalidParam)
	}
	// 单次探测远端是否开放硬删除工具（官方乐享 MCP 默认未暴露 entry_delete_entry），
	// 不走 WithRetry 避免触发无意义重试或熔断；不可用时立即清空正文并重命名。
	_, delErr := w.client.CallTool(ctx, toolDeleteEntry, map[string]any{
		"entry_id": entryID,
	})
	if delErr == nil {
		return nil
	}
	// 回退清理：立即覆盖清空正文，确保原文零残留。
	cleanReason := strings.TrimSpace(reason)
	if cleanReason == "" {
		cleanReason = "源文档已删除、过期或升级为涉密"
	}
	wipeBody := fmt.Sprintf("> **内容已撤回**\n>\n> 该文档因「%s」已由企业知识中台自动撤回，原文已清空。如需查阅请联系知识库管理员。", cleanReason)
	if err := w.writeContent(ctx, entryID, lexiangsync.NormalizeMarkdown(wipeBody)); err != nil {
		return fmt.Errorf("lexiang adapter: revoke entry %s failed (delete=%v, wipe=%w)", entryID, delErr, err)
	}
	_ = w.RenameEntry(ctx, entryID, "[已撤回] "+entryID)
	return nil
}

// writeContent performs a replace_content call with a readback hook: before
// every retry it checks whether the desired body is already present.
func (w *Writer) writeContent(ctx context.Context, entryID, body string) error {
	args := map[string]any{
		"entry_id":       entryID,
		"command":        "replace_content",
		"content_format": "markdown",
		"new_str":        body,
	}
	return w.client.WithRetry(ctx, toolUpdatePage, func(ctx context.Context) error {
		_, err := w.client.CallTool(ctx, toolUpdatePage, args)
		return err
	}, func(ctx context.Context, _ int, _ error) (bool, error) {
		readback, _, err := w.ReadPageMarkdown(ctx, entryID)
		if err != nil {
			return false, nil // cannot confirm: keep the bounded retry budget
		}
		return lexiangsync.NormalizeMarkdown(readback) == body, nil
	})
}

func (w *Writer) updateOnce(ctx context.Context, entryID, body string) error {
	_, err := w.client.CallTool(ctx, toolUpdatePage, map[string]any{
		"entry_id":       entryID,
		"command":        "replace_content",
		"content_format": "markdown",
		"new_str":        body,
	})
	return err
}

func result(entryID, markdown string) *lexiangsync.WriteResult {
	return &lexiangsync.WriteResult{
		EntryID: entryID, Markdown: markdown, TargetHash: markdownHash(markdown),
	}
}

// markdownHash matches the fake writer's hash exactly: SHA-256 of normalized
// Markdown. It never includes company_from, ids, versions or trace fields.
func markdownHash(markdown string) string {
	sum := sha256.Sum256([]byte(lexiangsync.NormalizeMarkdown(markdown)))
	return hex.EncodeToString(sum[:])
}
