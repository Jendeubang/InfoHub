package artifacthub

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/extension/chataudit"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// GeneratedArtifact 表示一条由机器人、Web 对话或手动导出沉淀的产物记录。
type GeneratedArtifact struct {
	ID              string    `json:"id" gorm:"column:id"`
	TenantID        uint64    `json:"tenant_id" gorm:"column:tenant_id"`
	OwnerUserID     string    `json:"owner_user_id" gorm:"column:owner_user_id"`
	OwnerName       string    `json:"owner_name" gorm:"column:owner_name"`
	SourceChannel   string    `json:"source_channel" gorm:"column:source_channel"` // web | im_wecom | im_other | manual
	SessionID       string    `json:"session_id" gorm:"column:session_id"`
	SessionTitle    string    `json:"session_title" gorm:"column:session_title"`
	MessageID       string    `json:"message_id" gorm:"column:message_id"`
	Title           string    `json:"title" gorm:"column:title"`
	FileName        string    `json:"file_name" gorm:"column:file_name"`
	FileType        string    `json:"file_type" gorm:"column:file_type"` // .pdf | .docx | .xlsx | .md
	MimeType        string    `json:"mime_type" gorm:"column:mime_type"`
	FileSize        int64     `json:"file_size" gorm:"column:file_size"`
	ContentMarkdown string    `json:"content_markdown,omitempty" gorm:"column:content_markdown"`
	StoragePath     string    `json:"-" gorm:"column:storage_path"`
	CreatedAt       time.Time `json:"created_at" gorm:"column:created_at"`
}

// ArchiveToKBFn 由 container 注入，用于一键将产物归档入知识库（并自动走文件夹负责人审核门禁）。
type ArchiveToKBFn func(ctx context.Context, tenantID uint64, kbID, title, markdown string) (knowledgeID string, pendingApproval bool, message string, err error)

var (
	tableMu     sync.Mutex
	tableOnce   sync.Map
	globalStore atomic.Pointer[Store]
)

// Store 负责产物持久化与文件存储。
type Store struct {
	db      *gorm.DB
	baseDir string
}

func NewStore(db *gorm.DB) *Store {
	base := strings.TrimSpace(os.Getenv("EXT_ARTIFACT_DIR"))
	if base == "" {
		if dataDir := strings.TrimSpace(os.Getenv("LOCAL_STORAGE_BASE_DIR")); dataDir != "" {
			base = filepath.Join(dataDir, "ext_artifacts")
		} else {
			base = filepath.Join(".", "data", "ext_artifacts")
		}
	}
	return &Store{db: db, baseDir: base}
}

func SetGlobalStore(s *Store) { globalStore.Store(s) }
func GetGlobalStore() *Store  { return globalStore.Load() }

func ensureArtifactTable(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if _, ok := tableOnce.Load(db); ok {
		return nil
	}
	tableMu.Lock()
	defer tableMu.Unlock()
	if _, ok := tableOnce.Load(db); ok {
		return nil
	}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS ext_generated_artifacts (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL DEFAULT 0,
			owner_user_id TEXT NOT NULL DEFAULT '',
			owner_name TEXT NOT NULL DEFAULT '',
			source_channel TEXT NOT NULL DEFAULT 'web',
			session_id TEXT NOT NULL DEFAULT '',
			session_title TEXT NOT NULL DEFAULT '',
			message_id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			file_name TEXT NOT NULL,
			file_type TEXT NOT NULL,
			mime_type TEXT NOT NULL DEFAULT '',
			file_size BIGINT NOT NULL DEFAULT 0,
			content_markdown TEXT NOT NULL DEFAULT '',
			storage_path TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			deleted_at TIMESTAMP NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ext_artifacts_tenant_created ON ext_generated_artifacts(tenant_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_ext_artifacts_owner ON ext_generated_artifacts(tenant_id, owner_user_id)`,
	}
	for _, ddl := range ddls {
		if err := db.Exec(ddl).Error; err != nil {
			return fmt.Errorf("ensure ext_generated_artifacts: %w", err)
		}
	}
	tableOnce.Store(db, true)
	return nil
}

// ---------------- 自动识别机器人生成文档/PDF 意图 ----------------

var (
	actionVerbRe = regexp.MustCompile(`(?i)(生成|写一?份|起草|整理成?|导出|制作|输出|编写|撰写|汇总成?|形成|存为|保存为|沉淀|帮我写|给我写|做一?份)`)
	docNounRe    = regexp.MustCompile(`(?i)(文档|pdf|word|docx|excel|xlsx|表格|报告|方案|总结|纪要|清单|制度|规范|说明书|合同|计划|周报|月报|日报|报价单|大纲|手册|协议|简历|公告|通知|产物)`)
	explicitFmt  = regexp.MustCompile(`(?i)(生成|导出|输出|转成?|做成?|保存为|存为|写一?份).{0,24}(pdf|word|docx|excel|xlsx|markdown)`)
	headingRe    = regexp.MustCompile(`(?m)^#{1,3}\s+(.+)$`)
)

// DetectDocumentGenerationIntent 判断一次对话/机器人回复是否属于“文档/PDF/表格生成类”产出。
func DetectDocumentGenerationIntent(query, answer string) (shouldCapture bool, format string, suggestedTitle string) {
	q := strings.TrimSpace(query)
	a := strings.TrimSpace(answer)
	if q == "" || utf8.RuneCountInString(a) < 80 {
		return false, "", ""
	}
	// 排除拒答、权限不足或报错兜底
	for _, reject := range []string{
		"没有相关记录", "无法回答", "权限不足", "群聊中已自动屏蔽", "暂无相关知识", "服务暂时不可用", "请稍后重试",
	} {
		if strings.Contains(a, reject) && utf8.RuneCountInString(a) < 260 {
			return false, "", ""
		}
	}

	hasIntent := explicitFmt.MatchString(q) || (actionVerbRe.MatchString(q) && docNounRe.MatchString(q))
	if !hasIntent {
		return false, "", ""
	}

	ql := strings.ToLower(q)
	switch {
	case strings.Contains(ql, "pdf"):
		format = "pdf"
	case strings.Contains(ql, "word") || strings.Contains(ql, "docx"):
		format = "docx"
	case strings.Contains(ql, "excel") || strings.Contains(ql, "xlsx") ||
		(strings.Contains(q, "表格") && strings.Contains(a, "|---")):
		format = "xlsx"
	default:
		format = "md"
	}

	// 优先从回复首行一级/二级标题提取文档名，否则清洗用户提问
	if m := headingRe.FindStringSubmatch(a); len(m) >= 2 {
		suggestedTitle = sanitizeFileNameBase(stripInlineMD(m[1]))
	}
	if suggestedTitle == "" {
		suggestedTitle = sanitizeFileNameBase(q)
	}
	return true, format, suggestedTitle
}

// CreateInput 创建产物入参。
type CreateInput struct {
	TenantID        uint64
	OwnerUserID     string
	OwnerName       string
	SourceChannel   string
	SessionID       string
	SessionTitle    string
	MessageID       string
	Title           string
	Format          string // pdf | docx | xlsx | md
	ContentMarkdown string
}

// Create 生成真实文件并落库。
func (s *Store) Create(ctx context.Context, in CreateInput) (*GeneratedArtifact, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("artifact store unavailable")
	}
	if err := ensureArtifactTable(s.db); err != nil {
		return nil, err
	}
	content := strings.TrimSpace(in.ContentMarkdown)
	if content == "" {
		return nil, fmt.Errorf("文档内容不能为空")
	}
	baseTitle := sanitizeFileNameBase(in.Title)
	data, ext, mimeType, err := RenderArtifactBytes(in.Format, baseTitle, content)
	if err != nil {
		return nil, fmt.Errorf("render artifact (%s): %w", in.Format, err)
	}

	id := uuid.New().String()
	fileName := baseTitle + ext
	storagePath := ""
	if s.baseDir != "" {
		dir := filepath.Join(s.baseDir, fmt.Sprintf("t%d", in.TenantID))
		if mkErr := os.MkdirAll(dir, 0o755); mkErr == nil {
			fp := filepath.Join(dir, id+ext)
			if wErr := os.WriteFile(fp, data, 0o644); wErr == nil {
				storagePath = fp
			}
		}
	}

	ownerID := strings.TrimSpace(in.OwnerUserID)
	ownerName := strings.TrimSpace(in.OwnerName)
	if ownerName == "" && ownerID != "" {
		ownerName = s.resolveDisplayName(ctx, ownerID)
	}
	channel := strings.TrimSpace(in.SourceChannel)
	if channel == "" {
		channel = "web"
	}
	now := time.Now().UTC()

	art := &GeneratedArtifact{
		ID:              id,
		TenantID:        in.TenantID,
		OwnerUserID:     ownerID,
		OwnerName:       ownerName,
		SourceChannel:   channel,
		SessionID:       strings.TrimSpace(in.SessionID),
		SessionTitle:    strings.TrimSpace(in.SessionTitle),
		MessageID:       strings.TrimSpace(in.MessageID),
		Title:           baseTitle,
		FileName:        fileName,
		FileType:        ext,
		MimeType:        mimeType,
		FileSize:        int64(len(data)),
		ContentMarkdown: content,
		StoragePath:     storagePath,
		CreatedAt:       now,
	}

	if err := s.db.WithContext(ctx).Table("ext_generated_artifacts").Create(art).Error; err != nil {
		return nil, fmt.Errorf("save artifact record: %w", err)
	}
	return art, nil
}

// AutoCaptureBotReply 供 IM 机器人与 Web 对话在回复完成时自动沉淀生成的文档/PDF/Word/Excel 到产物库。
// 若未命中文档生成意图或存储未初始化，静默返回 nil。
func AutoCaptureBotReply(
	ctx context.Context,
	tenantID uint64,
	ownerUserID, ownerName, sourceChannel, sessionID, sessionTitle, messageID, query, answer string,
) *GeneratedArtifact {
	s := GetGlobalStore()
	if s == nil {
		return nil
	}
	ok, format, title := DetectDocumentGenerationIntent(query, answer)
	if !ok {
		return nil
	}
	// 同消息防重复沉淀
	if messageID != "" && s.db != nil && ensureArtifactTable(s.db) == nil {
		var existing GeneratedArtifact
		_ = s.db.WithContext(ctx).Table("ext_generated_artifacts").
			Where("message_id = ? AND deleted_at IS NULL", messageID).
			Limit(1).Scan(&existing).Error
		if existing.ID != "" {
			return &existing
		}
	}
	art, err := s.Create(ctx, CreateInput{
		TenantID:        tenantID,
		OwnerUserID:     ownerUserID,
		OwnerName:       ownerName,
		SourceChannel:   sourceChannel,
		SessionID:       sessionID,
		SessionTitle:    sessionTitle,
		MessageID:       messageID,
		Title:           title,
		Format:          format,
		ContentMarkdown: answer,
	})
	if err != nil {
		logger.Warnf(ctx, "[ArtifactHub] auto-capture failed: channel=%s err=%v", sourceChannel, err)
		return nil
	}
	logger.Infof(ctx, "[ArtifactHub] auto-captured artifact: id=%s file=%s channel=%s owner=%s",
		art.ID, art.FileName, sourceChannel, ownerUserID)
	return art
}

func (s *Store) resolveDisplayName(ctx context.Context, userID string) string {
	if s == nil || s.db == nil || userID == "" {
		return userID
	}
	if s.db.Migrator().HasTable("wecom_user") {
		var name string
		_ = s.db.WithContext(ctx).Table("wecom_user").
			Where("(userid = ? OR id = ? OR local_user_id = ?) AND deleted_at IS NULL", userID, userID, userID).
			Limit(1).Pluck("name", &name).Error
		if strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
	}
	if s.db.Migrator().HasTable("users") {
		var u struct {
			Username string `gorm:"column:username"`
			Email    string `gorm:"column:email"`
		}
		_ = s.db.WithContext(ctx).Table("users").Select("username, email").Where("id = ?", userID).Limit(1).Scan(&u).Error
		if strings.TrimSpace(u.Username) != "" {
			return strings.TrimSpace(u.Username)
		}
		if strings.TrimSpace(u.Email) != "" {
			return strings.TrimSpace(u.Email)
		}
	}
	return userID
}

// resolveCallerIdentitySet 将当前登录用户的 local user_id 与企微 userid/id 全部归并，
// 让员工在企微机器人里生成的产物也能自动出现在其中台「产物」库中！
func (s *Store) resolveCallerIdentitySet(ctx context.Context) []string {
	seen := make(map[string]bool)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v != "" {
			seen[v] = true
		}
	}
	if uid, ok := types.UserIDFromContext(ctx); ok {
		add(uid)
	}
	if bound, ok := types.BoundLocalUserIDFromContext(ctx); ok {
		add(bound)
	}
	if s != nil && s.db != nil && len(seen) > 0 && s.db.Migrator().HasTable("wecom_user") {
		probe := make([]string, 0, len(seen))
		for k := range seen {
			probe = append(probe, k)
		}
		var rows []struct {
			ID          string `gorm:"column:id"`
			UserID      string `gorm:"column:userid"`
			LocalUserID string `gorm:"column:local_user_id"`
		}
		_ = s.db.WithContext(ctx).Table("wecom_user").
			Select("id, userid, local_user_id").
			Where("(userid IN ? OR id IN ? OR local_user_id IN ?) AND deleted_at IS NULL", probe, probe, probe).
			Scan(&rows).Error
		for _, r := range rows {
			add(r.ID)
			add(r.UserID)
			add(r.LocalUserID)
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	return out
}

// ---------------- HTTP Handler ----------------

type Handler struct {
	store     *Store
	archiveFn ArchiveToKBFn
}

func NewHandler(store *Store) *Handler {
	return &Handler{store: store}
}

func (h *Handler) SetArchiveToKBFn(fn ArchiveToKBFn) {
	if h != nil {
		h.archiveFn = fn
	}
}

type guards interface {
	Viewer() gin.HandlerFunc
	Contributor() gin.HandlerFunc
}

// RegisterRoutes 将产物沉淀接口挂载到 /api/v1/ext/artifacts。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/ext/artifacts", g.Viewer())
	{
		grp.GET("", h.List)
		grp.POST("", h.CreateManual)
		grp.GET("/:id/content", h.GetContent)
		grp.GET("/:id/download", h.Download)
		grp.DELETE("/:id", h.Delete)
	}
	r.POST("/ext/artifacts/:id/archive-kb", g.Contributor(), h.ArchiveToKB)
}

func canViewAllArtifacts(ctx context.Context) bool {
	if types.IsSystemAdminFromContext(ctx) {
		return true
	}
	role := types.TenantRoleFromContext(ctx)
	return role == types.TenantRoleAdmin || role == types.TenantRoleOwner
}

// List 处理 GET /api/v1/ext/artifacts
func (h *Handler) List(c *gin.Context) {
	if h.store == nil || h.store.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "artifact store unavailable"})
		return
	}
	ctx := c.Request.Context()
	if err := ensureArtifactTable(h.store.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	scope := strings.ToLower(strings.TrimSpace(c.DefaultQuery("scope", "mine")))
	if scope == "all" && !canViewAllArtifacts(ctx) {
		scope = "mine"
	}
	keyword := strings.TrimSpace(c.Query("keyword"))
	source := strings.TrimSpace(c.Query("source"))
	rawTypes := strings.TrimSpace(c.Query("file_types"))
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "30"))
	if pageSize < 1 || pageSize > 100 {
		pageSize = 30
	}

	q := h.store.db.WithContext(ctx).Table("ext_generated_artifacts").
		Where("deleted_at IS NULL")
	if tenantID > 0 {
		q = q.Where("tenant_id = ? OR tenant_id = 0", tenantID)
	}
	if scope != "all" {
		ids := h.store.resolveCallerIdentitySet(ctx)
		if len(ids) > 0 {
			q = q.Where("owner_user_id IN ?", ids)
		} else {
			q = q.Where("1 = 0")
		}
	}
	if source != "" && source != "all" {
		if source == "im" {
			q = q.Where("source_channel LIKE ?", "im%")
		} else {
			q = q.Where("source_channel = ?", source)
		}
	}
	if keyword != "" {
		like := "%" + strings.ToLower(keyword) + "%"
		q = q.Where("(LOWER(file_name) LIKE ? OR LOWER(title) LIKE ? OR LOWER(session_title) LIKE ?)", like, like, like)
	}
	if rawTypes != "" {
		parts := strings.Split(rawTypes, ",")
		typesClean := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.ToLower(strings.TrimSpace(p))
			if p != "" {
				if !strings.HasPrefix(p, ".") {
					p = "." + p
				}
				typesClean = append(typesClean, p)
			}
		}
		if len(typesClean) > 0 {
			q = q.Where("LOWER(file_type) IN ?", typesClean)
		}
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	var rows []GeneratedArtifact
	if err := q.Select("id, tenant_id, owner_user_id, owner_name, source_channel, session_id, session_title, message_id, title, file_name, file_type, mime_type, file_size, created_at").
		Order("created_at DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Scan(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success":      true,
		"data":         rows,
		"total":        total,
		"page":         page,
		"page_size":    pageSize,
		"can_view_all": canViewAllArtifacts(ctx),
	})
}

type createManualBody struct {
	Title         string `json:"title" binding:"required"`
	Content       string `json:"content" binding:"required"`
	Format        string `json:"format"` // pdf | docx | xlsx | md
	SessionID     string `json:"session_id"`
	SessionTitle  string `json:"session_title"`
	MessageID     string `json:"message_id"`
	SourceChannel string `json:"source_channel"`
}

// CreateManual 处理 POST /api/v1/ext/artifacts（Web 对话一键存为产物或产物页手动创建文档/PDF）。
func (h *Handler) CreateManual(c *gin.Context) {
	if h.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "artifact store unavailable"})
		return
	}
	var body createManualBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "title and content are required"})
		return
	}
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	ownerID, _ := types.UserIDFromContext(ctx)
	if ownerID == "" {
		ownerID, _ = types.BoundLocalUserIDFromContext(ctx)
	}
	channel := strings.TrimSpace(body.SourceChannel)
	if channel == "" {
		if body.SessionID != "" {
			channel = "web"
		} else {
			channel = "manual"
		}
	}
	art, err := h.store.Create(ctx, CreateInput{
		TenantID:        tenantID,
		OwnerUserID:     ownerID,
		SourceChannel:   channel,
		SessionID:       body.SessionID,
		SessionTitle:    body.SessionTitle,
		MessageID:       body.MessageID,
		Title:           body.Title,
		Format:          body.Format,
		ContentMarkdown: body.Content,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	chataudit.EmitEvent(ctx, types.AuditAction("artifact.generated.create"), "artifact", art.ID, map[string]any{
		"file_name": art.FileName,
		"file_type": art.FileType,
		"source":    art.SourceChannel,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": fmt.Sprintf("已沉淀至「产物」库：%s", art.FileName),
		"data":    art,
	})
}

func (h *Handler) loadOwnedArtifact(ctx context.Context, id string) (*GeneratedArtifact, error) {
	if h.store == nil || h.store.db == nil {
		return nil, fmt.Errorf("artifact store unavailable")
	}
	if err := ensureArtifactTable(h.store.db); err != nil {
		return nil, err
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	var art GeneratedArtifact
	q := h.store.db.WithContext(ctx).Table("ext_generated_artifacts").
		Where("id = ? AND deleted_at IS NULL", id)
	if tenantID > 0 {
		q = q.Where("tenant_id = ? OR tenant_id = 0", tenantID)
	}
	if err := q.Limit(1).Scan(&art).Error; err != nil {
		return nil, err
	}
	if art.ID == "" {
		return nil, nil
	}
	if !canViewAllArtifacts(ctx) {
		ids := h.store.resolveCallerIdentitySet(ctx)
		matched := false
		for _, cid := range ids {
			if cid == art.OwnerUserID {
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("forbidden")
		}
	}
	return &art, nil
}

// GetContent 处理 GET /api/v1/ext/artifacts/:id/content
func (h *Handler) GetContent(c *gin.Context) {
	art, err := h.loadOwnedArtifact(c.Request.Context(), strings.TrimSpace(c.Param("id")))
	if err != nil {
		if err.Error() == "forbidden" {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "无权查看该产物"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if art == nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "产物不存在"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": art})
}

// Download 处理 GET /api/v1/ext/artifacts/:id/download?format=pdf|docx|xlsx|md
func (h *Handler) Download(c *gin.Context) {
	art, err := h.loadOwnedArtifact(c.Request.Context(), strings.TrimSpace(c.Param("id")))
	if err != nil {
		if err.Error() == "forbidden" {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "无权下载该产物"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if art == nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "产物不存在"})
		return
	}

	reqFmt := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(c.Query("format")), "."))
	origFmt := strings.ToLower(strings.TrimPrefix(art.FileType, "."))

	var data []byte
	fileName := art.FileName
	mimeType := art.MimeType

	if (reqFmt == "" || reqFmt == origFmt) && art.StoragePath != "" {
		if b, rErr := os.ReadFile(art.StoragePath); rErr == nil && len(b) > 0 {
			data = b
		}
	}
	if len(data) == 0 {
		targetFmt := reqFmt
		if targetFmt == "" {
			targetFmt = origFmt
		}
		rendered, ext, mt, rErr := RenderArtifactBytes(targetFmt, art.Title, art.ContentMarkdown)
		if rErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": "生成下载文件失败: " + rErr.Error()})
			return
		}
		data = rendered
		fileName = sanitizeFileNameBase(art.Title) + ext
		mimeType = mt
	}

	c.Header("Content-Type", mimeType)
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fileName))
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, mimeType, data)
}

// Delete 处理 DELETE /api/v1/ext/artifacts/:id
func (h *Handler) Delete(c *gin.Context) {
	ctx := c.Request.Context()
	art, err := h.loadOwnedArtifact(ctx, strings.TrimSpace(c.Param("id")))
	if err != nil {
		if err.Error() == "forbidden" {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "无权删除该产物"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if art == nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "产物不存在"})
		return
	}
	now := time.Now().UTC()
	if err := h.store.db.WithContext(ctx).Table("ext_generated_artifacts").
		Where("id = ?", art.ID).
		Update("deleted_at", now).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if art.StoragePath != "" {
		_ = os.Remove(art.StoragePath)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "产物已删除"})
}

type archiveKBBody struct {
	KBID string `json:"kb_id" binding:"required"`
}

// ArchiveToKB 处理 POST /api/v1/ext/artifacts/:id/archive-kb（一键将产物沉淀入知识库）。
func (h *Handler) ArchiveToKB(c *gin.Context) {
	ctx := c.Request.Context()
	art, err := h.loadOwnedArtifact(ctx, strings.TrimSpace(c.Param("id")))
	if err != nil {
		if err.Error() == "forbidden" {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "无权操作该产物"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if art == nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "产物不存在"})
		return
	}
	var body archiveKBBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "kb_id is required"})
		return
	}
	if h.archiveFn == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "归档服务暂不可用"})
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	knowledgeID, pendingApproval, msg, aErr := h.archiveFn(ctx, tenantID, strings.TrimSpace(body.KBID), art.Title, art.ContentMarkdown)
	if aErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": "归档至知识库失败: " + aErr.Error()})
		return
	}
	if msg == "" {
		if pendingApproval {
			msg = "已提交至受控知识库，等待文件夹负责人审核通过后生效"
		} else {
			msg = "产物已成功归档录入知识库"
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success":          true,
		"pending_approval": pendingApproval,
		"message":          msg,
		"data": gin.H{
			"knowledge_id":     knowledgeID,
			"pending_approval": pendingApproval,
		},
	})
}
