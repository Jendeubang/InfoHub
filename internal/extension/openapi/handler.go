package openapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/extension/experience"
	"github.com/Tencent/WeKnora/internal/extension/fallback"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/extension/semantic"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const channelOpenAPI = "open-api"

// Handler 实现 /api/open/v1/* 数据中台标准化开放网关。
type Handler struct {
	store        *Store
	limiter      *RateLimiter
	kbSvc        interfaces.KnowledgeBaseService
	knowledgeSvc interfaces.KnowledgeService
	sessionSvc   interfaces.SessionService
	auditSvc        interfaces.AuditLogService
	answerGuard     *fallback.Guard
	semanticStore   *semantic.Store
	experienceStore *experience.Store
}

func NewHandler(
	store *Store,
	kbSvc interfaces.KnowledgeBaseService,
	knowledgeSvc interfaces.KnowledgeService,
	sessionSvc interfaces.SessionService,
	auditSvc interfaces.AuditLogService,
) *Handler {
	return &Handler{
		store:        store,
		limiter:      NewRateLimiter(0, 0),
		kbSvc:        kbSvc,
		knowledgeSvc: knowledgeSvc,
		sessionSvc:   sessionSvc,
		auditSvc:     auditSvc,
		answerGuard:  fallback.NewGuard(),
	}
}

// SetRateLimiter 允许测试或运维注入自定义限流器。
func (h *Handler) SetRateLimiter(l *RateLimiter) {
	h.limiter = l
}

// SetSemanticStore 注入业务语义与口径中心存储。
func (h *Handler) SetSemanticStore(s *semantic.Store) {
	h.semanticStore = s
}

// SetExperienceStore 注入排产与经营决策经验库存储。
func (h *Handler) SetExperienceStore(s *experience.Store) {
	h.experienceStore = s
}

// Store 返回底层开放网关存储实例（供 bizsync 复用流水与重放能力）。
func (h *Handler) Store() *Store {
	return h.store
}

// Spec 返回 OpenAPI 3.0.3 JSON 规范文档（公开只读）。
func (h *Handler) Spec(c *gin.Context) {
	c.JSON(http.StatusOK, BuildOpenAPISpec())
}

// RateLimitMiddleware 对 /api/open/v1/* 按 API Key / 调用主体执行令牌桶限流。
func (h *Handler) RateLimitMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if h.limiter == nil {
			c.Next()
			return
		}
		key := rateLimitSubject(c)
		allowed, retryAfter := h.limiter.Allow(key)
		if !allowed {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			writeOpenError(c, http.StatusTooManyRequests, "RATE_LIMITED", "open api rate limit exceeded")
			c.Abort()
			return
		}
		c.Next()
	}
}

func rateLimitSubject(c *gin.Context) string {
	ctx := c.Request.Context()
	if scope, ok := types.TenantAPIKeyScopeFromContext(ctx); ok && scope.KeyID > 0 {
		return fmt.Sprintf("key:%d", scope.KeyID)
	}
	if uid, ok := types.UserIDFromContext(ctx); ok && uid != "" {
		return "user:" + uid
	}
	return "ip:" + c.ClientIP()
}

// authContext 校验租户上下文、API Key 能力位，并处理受控的 X-Acting-User-ID 员工身份透传。
func (h *Handler) authContext(c *gin.Context, requiredCap types.APIKeyCapability) (context.Context, uint64, *types.TenantAPIKeyScope, string, bool) {
	if requiredCap == "" {
		return h.authContextAnyCap(c)
	}
	return h.authContextAnyCap(c, requiredCap)
}

// authContextAnyCap 允许持有任意指定能力位之一的 API Key（或 FullAccess / JWT）通过校验。
func (h *Handler) authContextAnyCap(c *gin.Context, allowedCaps ...types.APIKeyCapability) (context.Context, uint64, *types.TenantAPIKeyScope, string, bool) {
	ctx := c.Request.Context()
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok || tenantID == 0 {
		writeOpenError(c, http.StatusUnauthorized, "TENANT_REQUIRED", "authenticated workspace tenant required")
		return nil, 0, nil, "", false
	}

	var keyScope *types.TenantAPIKeyScope
	if s, hasScope := types.TenantAPIKeyScopeFromContext(ctx); hasScope {
		cp := s.Normalize()
		keyScope = &cp
		if !cp.FullAccess && len(allowedCaps) > 0 {
			permitted := false
			for _, capName := range allowedCaps {
				if capName != "" && cp.HasCapability(capName) {
					permitted = true
					break
				}
			}
			if !permitted {
				capNames := make([]string, 0, len(allowedCaps))
				for _, capName := range allowedCaps {
					capNames = append(capNames, string(capName))
				}
				writeOpenError(c, http.StatusForbidden, "CAPABILITY_DENIED",
					fmt.Sprintf("api key lacks required capability: %s", strings.Join(capNames, " or ")))
				return nil, 0, nil, "", false
			}
		}
	}

	// 受控员工身份透传（X-Acting-User-ID）：
	// 仅允许具备 FullAccess 或 impersonate 能力的 API Key（或系统管理员 JWT）代查，
	// 核验员工激活态后注入 UserIDContextKey，确保下游部门树/白名单/离职守卫完全生效。
	actingHeader := strings.TrimSpace(c.GetHeader("X-Acting-User-ID"))
	resolvedActing := ""
	if actingHeader != "" {
		allowedImpersonate := false
		if keyScope != nil {
			allowedImpersonate = keyScope.FullAccess || keyScope.HasCapability(types.APIKeyCapabilityImpersonate)
		} else {
			allowedImpersonate = types.IsSystemAdminFromContext(ctx)
		}
		if !allowedImpersonate {
			writeOpenError(c, http.StatusForbidden, "IMPERSONATE_DENIED",
				"X-Acting-User-ID requires impersonate or full_access capability")
			return nil, 0, nil, "", false
		}
		targetUID, err := h.store.ResolveActingUser(ctx, tenantID, actingHeader)
		if err != nil {
			if errors.Is(err, ErrUserDisabled) {
				writeOpenError(c, http.StatusForbidden, "USER_DISABLED", err.Error())
			} else {
				writeOpenError(c, http.StatusNotFound, "ACTING_USER_NOT_FOUND", err.Error())
			}
			return nil, 0, nil, "", false
		}
		resolvedActing = targetUID
		ctx = context.WithValue(ctx, types.UserIDContextKey, targetUID)
		// 透传给具体员工时剥离超管标记，强制走该员工真实的部门与白名单权限边界。
		ctx = context.WithValue(ctx, types.SystemAdminContextKey, false)
	}

	ctx = retrieval.WithPermissionState(ctx)
	return ctx, tenantID, keyScope, resolvedActing, true
}

// resolveAllowedKBIDs 校验请求中的 KB 列表是否全部落入 API Key 授权范围；
// 若请求未显式指定 KB，则自动收缩到 Key 允许的 KB 列表（或租户下全部 KB）。
func (h *Handler) resolveAllowedKBIDs(
	ctx context.Context, tenantID uint64, scope *types.TenantAPIKeyScope, requested []string,
) ([]string, error) {
	cleaned := make([]string, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, id := range requested {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}

	if len(cleaned) > 0 {
		if scope != nil {
			for _, id := range cleaned {
				if !scope.AllowsKnowledgeBase(id) {
					return nil, fmt.Errorf("knowledge base %s is outside api key scope", id)
				}
			}
		}
		return cleaned, nil
	}

	if scope != nil && len(scope.KnowledgeBaseIDs) > 0 {
		out := make([]string, 0, len(scope.KnowledgeBaseIDs))
		for _, id := range scope.KnowledgeBaseIDs {
			if v := strings.TrimSpace(id); v != "" {
				out = append(out, v)
			}
		}
		return out, nil
	}

	if h.kbSvc != nil {
		kbs, err := h.kbSvc.ListKnowledgeBasesByTenantID(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(kbs))
		for _, kb := range kbs {
			if kb != nil && kb.ID != "" {
				out = append(out, kb.ID)
			}
		}
		return out, nil
	}
	return nil, nil
}

// ListKnowledgeBases GET /api/open/v1/knowledge-bases
func (h *Handler) ListKnowledgeBases(c *gin.Context) {
	start := time.Now()
	ctx, tenantID, scope, acting, ok := h.authContext(c, types.APIKeyCapabilityRetrieve)
	if !ok {
		return
	}
	if h.kbSvc == nil {
		writeOpenError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "knowledge base service unavailable")
		return
	}
	kbs, err := h.kbSvc.ListKnowledgeBasesByTenantID(ctx, tenantID)
	if err != nil {
		h.emitAudit(ctx, tenantID, scope, acting, "list_kbs", nil, http.StatusInternalServerError, start, err)
		writeOpenError(c, http.StatusInternalServerError, "LIST_KBS_FAILED", err.Error())
		return
	}
	type kbSummary struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
		Type        string `json:"type,omitempty"`
	}
	out := make([]kbSummary, 0, len(kbs))
	for _, kb := range kbs {
		if kb == nil {
			continue
		}
		if scope != nil && !scope.AllowsKnowledgeBase(kb.ID) {
			continue
		}
		out = append(out, kbSummary{
			ID:          kb.ID,
			Name:        kb.Name,
			Description: kb.Description,
			Type:        kb.Type,
		})
	}
	h.emitAudit(ctx, tenantID, scope, acting, "list_kbs", nil, http.StatusOK, start, nil)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    gin.H{"knowledge_bases": out, "total": len(out)},
	})
}

type upsertDocumentRequest struct {
	KBID             string            `json:"kb_id"`
	ExternalID       string            `json:"external_id"`
	SourceSystem     string            `json:"source_system"`
	SourceURL        string            `json:"source_url"`
	Title            string            `json:"title"`
	Content          string            `json:"content"`
	Format           string            `json:"format"`
	SensitivityLevel string            `json:"sensitivity_level"`
	OwnerDeptID      *int64            `json:"owner_dept_id"`
	Metadata         map[string]string `json:"metadata"`
}

// IngestStructuredRequest 描述一条结构化入湖请求（供 OpenAPI 单条/批量、bizsync 连接器与失败重放复用）。
type IngestStructuredRequest struct {
	KBID             string            `json:"kb_id"`
	ExternalID       string            `json:"external_id"`
	SourceSystem     string            `json:"source_system"`
	SourceURL        string            `json:"source_url"`
	ConnectorID      string            `json:"connector_id,omitempty"`
	TriggerType      string            `json:"trigger_type,omitempty"`
	Title            string            `json:"title"`
	Content          string            `json:"content"`
	Format           string            `json:"format"`
	SensitivityLevel string            `json:"sensitivity_level"`
	OwnerDeptID      *int64            `json:"owner_dept_id"`
	Metadata         map[string]string `json:"metadata"`
}

// IngestItemResult 描述单条结构化入湖的处理结果。
type IngestItemResult struct {
	Success      bool   `json:"success"`
	HTTPStatus   int    `json:"-"`
	Action       string `json:"action,omitempty"`
	KnowledgeID  string `json:"knowledge_id,omitempty"`
	KBID         string `json:"kb_id,omitempty"`
	ExternalID   string `json:"external_id,omitempty"`
	Title        string `json:"title,omitempty"`
	ParseStatus  string `json:"parse_status,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

// IngestStructuredItem 统一执行单条结构化文档的校验、幂等判重、入湖、元数据治理及流水记录。
func (h *Handler) IngestStructuredItem(
	ctx context.Context,
	tenantID uint64,
	scope *types.TenantAPIKeyScope,
	req IngestStructuredRequest,
) IngestItemResult {
	itemStart := time.Now()
	kbID := strings.TrimSpace(req.KBID)
	externalID := strings.TrimSpace(req.ExternalID)
	sourceSystem := strings.TrimSpace(req.SourceSystem)
	sourceURL := strings.TrimSpace(req.SourceURL)
	title := strings.TrimSpace(req.Title)
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "markdown"
	}
	triggerType := strings.TrimSpace(req.TriggerType)
	if triggerType == "" {
		triggerType = "openapi_push"
	}
	sensitivityRaw := strings.TrimSpace(req.SensitivityLevel)

	meta := make(map[string]string, len(req.Metadata)+3)
	for k, v := range req.Metadata {
		meta[k] = v
	}
	if externalID != "" {
		meta["external_id"] = externalID
	}
	if sourceSystem != "" {
		meta["source_system"] = sourceSystem
	}
	if sourceURL != "" {
		meta["source_url"] = sourceURL
	}
	metaJSONBytes, _ := json.Marshal(meta)
	metaJSON := string(metaJSONBytes)

	recordFail := func(httpStatus int, code, msg string) IngestItemResult {
		if h.store != nil {
			_ = h.store.RecordIngestLog(ctx, &IngestLog{
				TenantID:         tenantID,
				KBID:             kbID,
				ExternalID:       externalID,
				SourceSystem:     sourceSystem,
				ConnectorID:      strings.TrimSpace(req.ConnectorID),
				TriggerType:      triggerType,
				Action:           "failed",
				Status:           "failed",
				Title:            title,
				SourceURL:        sourceURL,
				ContentSnapshot:  req.Content,
				Format:           format,
				SensitivityLevel: sensitivityRaw,
				OwnerDeptID:      req.OwnerDeptID,
				MetadataJSON:     metaJSON,
				ErrorCode:        code,
				ErrorMessage:     msg,
				DurationMs:       time.Since(itemStart).Milliseconds(),
			})
		}
		return IngestItemResult{
			Success:      false,
			HTTPStatus:   httpStatus,
			Action:       "failed",
			KBID:         kbID,
			ExternalID:   externalID,
			Title:        title,
			ErrorCode:    code,
			ErrorMessage: msg,
		}
	}

	if h.knowledgeSvc == nil {
		return recordFail(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "knowledge service unavailable")
	}
	if kbID == "" {
		return recordFail(http.StatusBadRequest, "INVALID_REQUEST", "kb_id is required")
	}
	if scope != nil && !scope.AllowsKnowledgeBase(kbID) {
		return recordFail(http.StatusForbidden, "KB_SCOPE_DENIED", "kb_id is outside api key scope")
	}
	if title == "" || strings.TrimSpace(req.Content) == "" {
		return recordFail(http.StatusBadRequest, "INVALID_REQUEST", "title and content are required")
	}

	var sensitivity types.SensitivityLevel
	if sensitivityRaw != "" {
		parsed, valid := types.ParseSensitivityLevel(sensitivityRaw)
		if !valid {
			return recordFail(http.StatusBadRequest, "INVALID_SENSITIVITY",
				"sensitivity_level must be PUBLIC, INTERNAL, SENSITIVE, or RESTRICTED")
		}
		sensitivity = parsed
		sensitivityRaw = string(parsed)
	}

	ext := ".md"
	if format == "txt" {
		ext = ".txt"
	}
	customFileName := title
	if !strings.HasSuffix(strings.ToLower(title), ext) {
		customFileName = title + ext
	}
	sum := sha256.Sum256([]byte(customFileName + "\n" + req.Content))
	contentHash := hex.EncodeToString(sum[:])

	var existing *ExternalDocMapping
	if externalID != "" && h.store != nil {
		var err error
		existing, err = h.store.GetByExternalID(ctx, tenantID, kbID, externalID)
		if err != nil {
			return recordFail(http.StatusInternalServerError, "MAPPING_LOOKUP_FAILED", err.Error())
		}
		if existing != nil && existing.ContentHash != "" && existing.ContentHash == contentHash {
			_ = h.store.RecordIngestLog(ctx, &IngestLog{
				TenantID:         tenantID,
				KBID:             kbID,
				ExternalID:       externalID,
				KnowledgeID:      existing.KnowledgeID,
				SourceSystem:     sourceSystem,
				ConnectorID:      strings.TrimSpace(req.ConnectorID),
				TriggerType:      triggerType,
				Action:           "unchanged",
				Status:           "success",
				Title:            title,
				SourceURL:        sourceURL,
				Format:           format,
				SensitivityLevel: sensitivityRaw,
				OwnerDeptID:      req.OwnerDeptID,
				MetadataJSON:     metaJSON,
				DurationMs:       time.Since(itemStart).Milliseconds(),
			})
			return IngestItemResult{
				Success:     true,
				HTTPStatus:  http.StatusOK,
				Action:      "unchanged",
				KnowledgeID: existing.KnowledgeID,
				KBID:        kbID,
				ExternalID:  externalID,
				Title:       title,
			}
		}
	}

	fileHeader, err := buildInMemoryFileHeader(customFileName, []byte(req.Content))
	if err != nil {
		return recordFail(http.StatusInternalServerError, "BUILD_FILE_FAILED", err.Error())
	}
	knowledge, err := h.knowledgeSvc.CreateKnowledgeFromFile(
		ctx, kbID, fileHeader, meta, nil, customFileName, nil, channelOpenAPI, nil,
	)
	if err != nil {
		return recordFail(http.StatusBadRequest, "INGEST_FAILED", err.Error())
	}

	if h.store != nil {
		h.store.ApplyDocGovernanceMetadata(ctx, tenantID, kbID, knowledge.ID, sensitivity, req.OwnerDeptID)
	}

	action := "created"
	statusCode := http.StatusCreated
	if externalID != "" && h.store != nil {
		oldKnowledgeID := ""
		if existing != nil {
			oldKnowledgeID = existing.KnowledgeID
			action = "updated"
			statusCode = http.StatusOK
		}
		if mapErr := h.store.UpsertMapping(ctx, &ExternalDocMapping{
			TenantID:     tenantID,
			KBID:         kbID,
			ExternalID:   externalID,
			KnowledgeID:  knowledge.ID,
			SourceSystem: sourceSystem,
			ContentHash:  contentHash,
		}); mapErr != nil {
			return recordFail(http.StatusInternalServerError, "MAPPING_SAVE_FAILED", mapErr.Error())
		}
		if oldKnowledgeID != "" && oldKnowledgeID != knowledge.ID {
			delCtx := ctx
			if granted, gErr := access.WithKBTaskWrite(ctx, &types.KnowledgeBase{ID: kbID, TenantID: tenantID}, tenantID); gErr == nil {
				delCtx = granted
			}
			_ = h.knowledgeSvc.DeleteKnowledge(delCtx, oldKnowledgeID)
		}
	}

	if h.store != nil {
		_ = h.store.RecordIngestLog(ctx, &IngestLog{
			TenantID:         tenantID,
			KBID:             kbID,
			ExternalID:       externalID,
			KnowledgeID:      knowledge.ID,
			SourceSystem:     sourceSystem,
			ConnectorID:      strings.TrimSpace(req.ConnectorID),
			TriggerType:      triggerType,
			Action:           action,
			Status:           "success",
			Title:            knowledge.Title,
			SourceURL:        sourceURL,
			Format:           format,
			SensitivityLevel: sensitivityRaw,
			OwnerDeptID:      req.OwnerDeptID,
			MetadataJSON:     metaJSON,
			DurationMs:       time.Since(itemStart).Milliseconds(),
		})
	}

	return IngestItemResult{
		Success:     true,
		HTTPStatus:  statusCode,
		Action:      action,
		KnowledgeID: knowledge.ID,
		KBID:        kbID,
		ExternalID:  externalID,
		Title:       knowledge.Title,
		ParseStatus: knowledge.ParseStatus,
	}
}

// UpsertDocument POST /api/open/v1/documents
// 支持 JSON 与 multipart/form-data 两种写入方式；传入 external_id 时基于内容哈希实现真幂等更新。
func (h *Handler) UpsertDocument(c *gin.Context) {
	start := time.Now()
	ctx, tenantID, scope, acting, ok := h.authContext(c, types.APIKeyCapabilityIngest)
	if !ok {
		return
	}
	if h.knowledgeSvc == nil {
		writeOpenError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "knowledge service unavailable")
		return
	}

	ct := strings.ToLower(c.ContentType())
	if !strings.HasPrefix(ct, "multipart/form-data") {
		var req upsertDocumentRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "invalid json payload: "+err.Error())
			return
		}
		res := h.IngestStructuredItem(ctx, tenantID, scope, IngestStructuredRequest{
			KBID:             req.KBID,
			ExternalID:       req.ExternalID,
			SourceSystem:     req.SourceSystem,
			SourceURL:        req.SourceURL,
			TriggerType:      "openapi_push",
			Title:            req.Title,
			Content:          req.Content,
			Format:           req.Format,
			SensitivityLevel: req.SensitivityLevel,
			OwnerDeptID:      req.OwnerDeptID,
			Metadata:         req.Metadata,
		})
		if !res.Success {
			h.emitAudit(ctx, tenantID, scope, acting, "upsert_document", []string{res.KBID}, res.HTTPStatus, start, errors.New(res.ErrorMessage))
			writeOpenError(c, res.HTTPStatus, res.ErrorCode, res.ErrorMessage)
			return
		}
		h.emitAudit(ctx, tenantID, scope, acting, "upsert_document", []string{res.KBID}, res.HTTPStatus, start, nil)
		data := gin.H{
			"action":       res.Action,
			"knowledge_id": res.KnowledgeID,
			"kb_id":        res.KBID,
			"external_id":  res.ExternalID,
		}
		if res.Title != "" {
			data["title"] = res.Title
		}
		if res.ParseStatus != "" {
			data["parse_status"] = res.ParseStatus
		}
		c.JSON(res.HTTPStatus, gin.H{"success": true, "data": data})
		return
	}

	var (
		kbID           string
		externalID     string
		sourceSystem   string
		sourceURL      string
		customFileName string
		sensitivityRaw string
		ownerDeptID    *int64
		fileHeader     *multipart.FileHeader
		contentHash    string
		err            error
	)

	kbID = strings.TrimSpace(c.PostForm("kb_id"))
	externalID = strings.TrimSpace(c.PostForm("external_id"))
	sourceSystem = strings.TrimSpace(c.PostForm("source_system"))
	sourceURL = strings.TrimSpace(c.PostForm("source_url"))
	sensitivityRaw = strings.TrimSpace(c.PostForm("sensitivity_level"))
	if deptRaw := strings.TrimSpace(c.PostForm("owner_dept_id")); deptRaw != "" {
		if v, parseErr := strconv.ParseInt(deptRaw, 10, 64); parseErr == nil && v > 0 {
			ownerDeptID = &v
		}
	}
	fileHeader, err = c.FormFile("file")
	if err != nil {
		writeOpenError(c, http.StatusBadRequest, "INVALID_FILE", "file field is required: "+err.Error())
		return
	}
	customFileName = fileHeader.Filename
	if f, openErr := fileHeader.Open(); openErr == nil {
		sum := sha256.New()
		_, _ = io.Copy(sum, io.LimitReader(f, 64<<20))
		_ = f.Close()
		contentHash = hex.EncodeToString(sum.Sum(nil))
	}

	if kbID == "" {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "kb_id is required")
		return
	}
	if scope != nil && !scope.AllowsKnowledgeBase(kbID) {
		writeOpenError(c, http.StatusForbidden, "KB_SCOPE_DENIED", "kb_id is outside api key scope")
		return
	}

	var sensitivity types.SensitivityLevel
	if sensitivityRaw != "" {
		parsed, valid := types.ParseSensitivityLevel(sensitivityRaw)
		if !valid {
			writeOpenError(c, http.StatusBadRequest, "INVALID_SENSITIVITY",
				"sensitivity_level must be PUBLIC, INTERNAL, SENSITIVE, or RESTRICTED")
			return
		}
		sensitivity = parsed
		sensitivityRaw = string(parsed)
	}

	var existing *ExternalDocMapping
	if externalID != "" && h.store != nil {
		existing, err = h.store.GetByExternalID(ctx, tenantID, kbID, externalID)
		if err != nil {
			writeOpenError(c, http.StatusInternalServerError, "MAPPING_LOOKUP_FAILED", err.Error())
			return
		}
		if existing != nil && existing.ContentHash != "" && existing.ContentHash == contentHash {
			_ = h.store.RecordIngestLog(ctx, &IngestLog{
				TenantID:         tenantID,
				KBID:             kbID,
				ExternalID:       externalID,
				KnowledgeID:      existing.KnowledgeID,
				SourceSystem:     sourceSystem,
				TriggerType:      "openapi_push",
				Action:           "unchanged",
				Status:           "success",
				Title:            customFileName,
				SourceURL:        sourceURL,
				Format:           "file",
				SensitivityLevel: sensitivityRaw,
				OwnerDeptID:      ownerDeptID,
				DurationMs:       time.Since(start).Milliseconds(),
			})
			h.emitAudit(ctx, tenantID, scope, acting, "upsert_document", []string{kbID}, http.StatusOK, start, nil)
			c.JSON(http.StatusOK, gin.H{
				"success": true,
				"data": gin.H{
					"action":       "unchanged",
					"knowledge_id": existing.KnowledgeID,
					"kb_id":        kbID,
					"external_id":  externalID,
				},
			})
			return
		}
	}

	metadata := map[string]string{}
	if externalID != "" {
		metadata["external_id"] = externalID
	}
	if sourceSystem != "" {
		metadata["source_system"] = sourceSystem
	}
	if sourceURL != "" {
		metadata["source_url"] = sourceURL
	}

	knowledge, err := h.knowledgeSvc.CreateKnowledgeFromFile(
		ctx, kbID, fileHeader, metadata, nil, customFileName, nil, channelOpenAPI, nil,
	)
	if err != nil {
		if h.store != nil {
			_ = h.store.RecordIngestLog(ctx, &IngestLog{
				TenantID:         tenantID,
				KBID:             kbID,
				ExternalID:       externalID,
				SourceSystem:     sourceSystem,
				TriggerType:      "openapi_push",
				Action:           "failed",
				Status:           "failed",
				Title:            customFileName,
				SourceURL:        sourceURL,
				Format:           "file",
				SensitivityLevel: sensitivityRaw,
				OwnerDeptID:      ownerDeptID,
				ErrorCode:        "INGEST_FAILED",
				ErrorMessage:     err.Error(),
				DurationMs:       time.Since(start).Milliseconds(),
			})
		}
		h.emitAudit(ctx, tenantID, scope, acting, "upsert_document", []string{kbID}, http.StatusBadRequest, start, err)
		writeOpenError(c, http.StatusBadRequest, "INGEST_FAILED", err.Error())
		return
	}

	if h.store != nil {
		h.store.ApplyDocGovernanceMetadata(ctx, tenantID, kbID, knowledge.ID, sensitivity, ownerDeptID)
	}

	action := "created"
	statusCode := http.StatusCreated
	if externalID != "" && h.store != nil {
		oldKnowledgeID := ""
		if existing != nil {
			oldKnowledgeID = existing.KnowledgeID
			action = "updated"
			statusCode = http.StatusOK
		}
		if mapErr := h.store.UpsertMapping(ctx, &ExternalDocMapping{
			TenantID:     tenantID,
			KBID:         kbID,
			ExternalID:   externalID,
			KnowledgeID:  knowledge.ID,
			SourceSystem: sourceSystem,
			ContentHash:  contentHash,
		}); mapErr != nil {
			writeOpenError(c, http.StatusInternalServerError, "MAPPING_SAVE_FAILED", mapErr.Error())
			return
		}
		if oldKnowledgeID != "" && oldKnowledgeID != knowledge.ID {
			delCtx := ctx
			if granted, gErr := access.WithKBTaskWrite(ctx, &types.KnowledgeBase{ID: kbID, TenantID: tenantID}, tenantID); gErr == nil {
				delCtx = granted
			}
			_ = h.knowledgeSvc.DeleteKnowledge(delCtx, oldKnowledgeID)
		}
	}

	if h.store != nil {
		_ = h.store.RecordIngestLog(ctx, &IngestLog{
			TenantID:         tenantID,
			KBID:             kbID,
			ExternalID:       externalID,
			KnowledgeID:      knowledge.ID,
			SourceSystem:     sourceSystem,
			TriggerType:      "openapi_push",
			Action:           action,
			Status:           "success",
			Title:            knowledge.Title,
			SourceURL:        sourceURL,
			Format:           "file",
			SensitivityLevel: sensitivityRaw,
			OwnerDeptID:      ownerDeptID,
			DurationMs:       time.Since(start).Milliseconds(),
		})
	}

	h.emitAudit(ctx, tenantID, scope, acting, "upsert_document", []string{kbID}, statusCode, start, nil)
	c.JSON(statusCode, gin.H{
		"success": true,
		"data": gin.H{
			"action":       action,
			"knowledge_id": knowledge.ID,
			"kb_id":        kbID,
			"external_id":  externalID,
			"title":        knowledge.Title,
			"parse_status": knowledge.ParseStatus,
		},
	})
}

const maxBatchUpsertItems = 100

type batchUpsertDocumentsRequest struct {
	KBID         string                  `json:"kb_id"`
	SourceSystem string                  `json:"source_system"`
	Items        []upsertDocumentRequest `json:"items"`
}

// BatchUpsertDocuments POST /api/open/v1/documents/batch
// 单次最多支持 100 条结构化文档幂等入湖，单条失败不影响其余条目。
func (h *Handler) BatchUpsertDocuments(c *gin.Context) {
	start := time.Now()
	ctx, tenantID, scope, acting, ok := h.authContext(c, types.APIKeyCapabilityIngest)
	if !ok {
		return
	}
	var req batchUpsertDocumentsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "invalid batch json payload: "+err.Error())
		return
	}
	if len(req.Items) == 0 {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "items must not be empty")
		return
	}
	if len(req.Items) > maxBatchUpsertItems {
		writeOpenError(c, http.StatusBadRequest, "BATCH_TOO_LARGE",
			fmt.Sprintf("batch size %d exceeds maximum %d", len(req.Items), maxBatchUpsertItems))
		return
	}

	defaultKB := strings.TrimSpace(req.KBID)
	defaultSrc := strings.TrimSpace(req.SourceSystem)
	results := make([]IngestItemResult, 0, len(req.Items))
	kbSet := make(map[string]struct{})
	var created, updated, unchanged, failed int

	for _, item := range req.Items {
		kbID := strings.TrimSpace(item.KBID)
		if kbID == "" {
			kbID = defaultKB
		}
		src := strings.TrimSpace(item.SourceSystem)
		if src == "" {
			src = defaultSrc
		}
		if kbID != "" {
			kbSet[kbID] = struct{}{}
		}
		res := h.IngestStructuredItem(ctx, tenantID, scope, IngestStructuredRequest{
			KBID:             kbID,
			ExternalID:       item.ExternalID,
			SourceSystem:     src,
			SourceURL:        item.SourceURL,
			TriggerType:      "openapi_batch",
			Title:            item.Title,
			Content:          item.Content,
			Format:           item.Format,
			SensitivityLevel: item.SensitivityLevel,
			OwnerDeptID:      item.OwnerDeptID,
			Metadata:         item.Metadata,
		})
		switch res.Action {
		case "created":
			created++
		case "updated":
			updated++
		case "unchanged":
			unchanged++
		default:
			failed++
		}
		results = append(results, res)
	}

	kbIDs := make([]string, 0, len(kbSet))
	for k := range kbSet {
		kbIDs = append(kbIDs, k)
	}
	h.emitAudit(ctx, tenantID, scope, acting, "batch_upsert_documents", kbIDs, http.StatusOK, start, nil)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"total":     len(req.Items),
			"created":   created,
			"updated":   updated,
			"unchanged": unchanged,
			"failed":    failed,
			"results":   results,
		},
	})
}

// GetDocumentStatusByExternalID GET /api/open/v1/documents/by-external/:external_id/status
// 回查外部文档的解析状态、启用状态、报错信息与最近入湖流水。
func (h *Handler) GetDocumentStatusByExternalID(c *gin.Context) {
	start := time.Now()
	ctx, tenantID, scope, acting, ok := h.authContextAnyCap(c, types.APIKeyCapabilityRetrieve, types.APIKeyCapabilityIngest)
	if !ok {
		return
	}
	externalID := strings.TrimSpace(c.Param("external_id"))
	kbID := strings.TrimSpace(c.Query("kb_id"))
	if externalID == "" {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "external_id is required")
		return
	}
	if kbID != "" && scope != nil && !scope.AllowsKnowledgeBase(kbID) {
		writeOpenError(c, http.StatusForbidden, "KB_SCOPE_DENIED", "kb_id is outside api key scope")
		return
	}
	mapping, err := h.store.GetByExternalID(ctx, tenantID, kbID, externalID)
	if err != nil {
		writeOpenError(c, http.StatusInternalServerError, "MAPPING_LOOKUP_FAILED", err.Error())
		return
	}
	if mapping == nil {
		writeOpenError(c, http.StatusNotFound, "NOT_FOUND", "external document mapping not found")
		return
	}
	if scope != nil && !scope.AllowsKnowledgeBase(mapping.KBID) {
		writeOpenError(c, http.StatusForbidden, "KB_SCOPE_DENIED", "target document kb is outside api key scope")
		return
	}

	resp := gin.H{
		"external_id":   mapping.ExternalID,
		"kb_id":         mapping.KBID,
		"knowledge_id":  mapping.KnowledgeID,
		"source_system": mapping.SourceSystem,
		"content_hash":  mapping.ContentHash,
		"updated_at":    mapping.UpdatedAt,
	}
	if h.knowledgeSvc != nil && mapping.KnowledgeID != "" {
		if k, kErr := h.knowledgeSvc.GetKnowledgeByID(ctx, mapping.KnowledgeID); kErr == nil && k != nil {
			resp["title"] = k.Title
			resp["parse_status"] = k.ParseStatus
			resp["enable_status"] = k.EnableStatus
			resp["error_message"] = k.ErrorMessage
			resp["knowledge_updated_at"] = k.UpdatedAt
		}
	}
	if h.store != nil {
		if latest, lErr := h.store.GetLatestIngestLogByExternalID(ctx, tenantID, mapping.KBID, mapping.ExternalID); lErr == nil && latest != nil {
			resp["last_ingest"] = gin.H{
				"id":            latest.ID,
				"trigger_type":  latest.TriggerType,
				"action":        latest.Action,
				"status":        latest.Status,
				"source_url":    latest.SourceURL,
				"error_code":    latest.ErrorCode,
				"error_message": latest.ErrorMessage,
				"duration_ms":   latest.DurationMs,
				"created_at":    latest.CreatedAt,
			}
		}
	}
	h.emitAudit(ctx, tenantID, scope, acting, "document_status", []string{mapping.KBID}, http.StatusOK, start, nil)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}

// DeleteDocumentByExternalID DELETE /api/open/v1/documents/by-external/:external_id
func (h *Handler) DeleteDocumentByExternalID(c *gin.Context) {
	start := time.Now()
	ctx, tenantID, scope, acting, ok := h.authContext(c, types.APIKeyCapabilityIngest)
	if !ok {
		return
	}
	externalID := strings.TrimSpace(c.Param("external_id"))
	kbID := strings.TrimSpace(c.Query("kb_id"))
	if externalID == "" {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "external_id is required")
		return
	}
	if kbID != "" && scope != nil && !scope.AllowsKnowledgeBase(kbID) {
		writeOpenError(c, http.StatusForbidden, "KB_SCOPE_DENIED", "kb_id is outside api key scope")
		return
	}
	existing, err := h.store.GetByExternalID(ctx, tenantID, kbID, externalID)
	if err != nil {
		writeOpenError(c, http.StatusInternalServerError, "MAPPING_LOOKUP_FAILED", err.Error())
		return
	}
	if existing == nil {
		writeOpenError(c, http.StatusNotFound, "NOT_FOUND", "external document mapping not found")
		return
	}
	if scope != nil && !scope.AllowsKnowledgeBase(existing.KBID) {
		writeOpenError(c, http.StatusForbidden, "KB_SCOPE_DENIED", "target document kb is outside api key scope")
		return
	}
	deletedRows, err := h.store.DeleteByExternalID(ctx, tenantID, kbID, externalID)
	if err != nil {
		writeOpenError(c, http.StatusInternalServerError, "DELETE_FAILED", err.Error())
		return
	}
	deletedIDs := make([]string, 0, len(deletedRows))
	for _, row := range deletedRows {
		if h.knowledgeSvc != nil && row.KnowledgeID != "" {
			delCtx := ctx
			targetKB := row.KBID
			if targetKB == "" {
				targetKB = existing.KBID
			}
			if granted, gErr := access.WithKBTaskWrite(ctx, &types.KnowledgeBase{ID: targetKB, TenantID: tenantID}, tenantID); gErr == nil {
				delCtx = granted
			}
			if delErr := h.knowledgeSvc.DeleteKnowledge(delCtx, row.KnowledgeID); delErr != nil {
				h.emitAudit(ctx, tenantID, scope, acting, "delete_document", []string{targetKB}, http.StatusInternalServerError, start, delErr)
				writeOpenError(c, http.StatusInternalServerError, "DELETE_KNOWLEDGE_FAILED", delErr.Error())
				return
			}
		}
		deletedIDs = append(deletedIDs, row.KnowledgeID)
	}
	h.emitAudit(ctx, tenantID, scope, acting, "delete_document", []string{existing.KBID}, http.StatusOK, start, nil)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"external_id":           externalID,
			"deleted_knowledge_ids": deletedIDs,
		},
	})
}

type retrieveRequest struct {
	Query            string   `json:"query" binding:"required"`
	KnowledgeBaseIDs []string `json:"knowledge_base_ids"`
	KnowledgeIDs     []string `json:"knowledge_ids"`
	TopK             int      `json:"top_k"`
	VectorThreshold  *float64 `json:"vector_threshold"`
	KeywordThreshold *float64 `json:"keyword_threshold"`
}

type retrievedChunk struct {
	ChunkID        string  `json:"chunk_id"`
	KnowledgeID    string  `json:"knowledge_id"`
	KnowledgeTitle string  `json:"knowledge_title"`
	KBID           string  `json:"kb_id"`
	Score          float64 `json:"score"`
	VectorScore    float64 `json:"vector_score,omitempty"`
	Content        string  `json:"content"`
	ChunkIndex     int     `json:"chunk_index"`
}

// Retrieve POST /api/open/v1/retrieve
// 纯知识检索召回接口：不绑定 LLM 总结，返回经过权限与生命周期过滤后的结构化 Top-K 片段。
func (h *Handler) Retrieve(c *gin.Context) {
	start := time.Now()
	ctx, tenantID, scope, acting, ok := h.authContext(c, types.APIKeyCapabilityRetrieve)
	if !ok {
		return
	}
	if h.sessionSvc == nil {
		writeOpenError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "retrieval service unavailable")
		return
	}
	var req retrieveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "invalid retrieve payload: "+err.Error())
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "query is required")
		return
	}
	kbIDs, err := h.resolveAllowedKBIDs(ctx, tenantID, scope, req.KnowledgeBaseIDs)
	if err != nil {
		writeOpenError(c, http.StatusForbidden, "KB_SCOPE_DENIED", err.Error())
		return
	}
	topK := req.TopK
	if topK <= 0 {
		topK = 5
	}
	if topK > 50 {
		topK = 50
	}
	opts := &types.KnowledgeSearchOptions{
		MatchCount:       topK,
		VectorThreshold:  req.VectorThreshold,
		KeywordThreshold: req.KeywordThreshold,
	}
	result, err := h.sessionSvc.SearchKnowledge(ctx, kbIDs, req.KnowledgeIDs, nil, query, opts)
	if err != nil {
		h.emitAudit(ctx, tenantID, scope, acting, "retrieve", kbIDs, http.StatusInternalServerError, start, err)
		writeOpenError(c, http.StatusInternalServerError, "RETRIEVE_FAILED", err.Error())
		return
	}

	items := make([]retrievedChunk, 0)
	if result != nil {
		for _, r := range result.Results {
			if r == nil {
				continue
			}
			items = append(items, retrievedChunk{
				ChunkID:        r.ID,
				KnowledgeID:    r.KnowledgeID,
				KnowledgeTitle: r.KnowledgeTitle,
				KBID:           r.KnowledgeBaseID,
				Score:          r.Score,
				VectorScore:    r.VectorScore,
				Content:        r.Content,
				ChunkIndex:     r.ChunkIndex,
			})
		}
	}

	h.emitAudit(ctx, tenantID, scope, acting, "retrieve", kbIDs, http.StatusOK, start, nil)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"query":             query,
			"results":           items,
			"total":             len(items),
			"permission_denied": retrieval.PermissionDenied(ctx) && len(items) == 0,
		},
	})
}

type askRequest struct {
	Query            string   `json:"query" binding:"required"`
	KnowledgeBaseIDs []string `json:"knowledge_base_ids"`
	KnowledgeIDs     []string `json:"knowledge_ids"`
	SessionID        string   `json:"session_id"`
	Stream           bool     `json:"stream"`
}

// Ask POST /api/open/v1/ask
// 托管知识问答：复用完整权限守卫、敏感本地/非敏感云端混合路由与防幻觉兜底，支持同步 JSON 与 SSE 流式。
func (h *Handler) Ask(c *gin.Context) {
	start := time.Now()
	ctx, tenantID, scope, acting, ok := h.authContext(c, types.APIKeyCapabilityChat)
	if !ok {
		return
	}
	if h.sessionSvc == nil {
		writeOpenError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "session service unavailable")
		return
	}
	var req askRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "invalid ask payload: "+err.Error())
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeOpenError(c, http.StatusBadRequest, "INVALID_REQUEST", "query is required")
		return
	}
	kbIDs, err := h.resolveAllowedKBIDs(ctx, tenantID, scope, req.KnowledgeBaseIDs)
	if err != nil {
		writeOpenError(c, http.StatusForbidden, "KB_SCOPE_DENIED", err.Error())
		return
	}

	session := &types.Session{
		ID:       strings.TrimSpace(req.SessionID),
		TenantID: tenantID,
		Title:    "OpenAPI Session",
	}
	if session.ID == "" {
		session.ID = uuid.NewString()
	}

	bus := event.NewEventBus()
	var (
		mu         sync.Mutex
		answerBuf  strings.Builder
		citations  []retrievedChunk
		qaErr      error
		isFallback bool
	)
	doneCh := make(chan struct{})
	var doneOnce sync.Once
	markDone := func() { doneOnce.Do(func() { close(doneCh) }) }

	if req.Stream {
		c.Writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.Writer.Header().Set("Connection", "keep-alive")
		c.Status(http.StatusOK)
	}

	bus.On(event.EventAgentReferences, func(_ context.Context, evt event.Event) error {
		data, ok := evt.Data.(event.AgentReferencesData)
		if !ok {
			return nil
		}
		list := convertEventReferences(data.References)
		mu.Lock()
		citations = list
		mu.Unlock()
		if req.Stream {
			writeSSE(c, "citations", list)
		}
		return nil
	})
	bus.On(event.EventAgentFinalAnswer, func(_ context.Context, evt event.Event) error {
		data, ok := evt.Data.(event.AgentFinalAnswerData)
		if !ok {
			return nil
		}
		mu.Lock()
		if data.Replace {
			answerBuf.Reset()
		}
		if data.Content != "" {
			answerBuf.WriteString(data.Content)
		}
		if data.IsFallback {
			isFallback = true
		}
		mu.Unlock()
		if req.Stream && data.Content != "" {
			writeSSE(c, "delta", gin.H{"content": data.Content, "replace": data.Replace})
		}
		if data.Done {
			markDone()
		}
		return nil
	})
	bus.On(event.EventError, func(_ context.Context, evt event.Event) error {
		if data, ok := evt.Data.(event.ErrorData); ok && data.Error != "" {
			mu.Lock()
			qaErr = errors.New(data.Error)
			mu.Unlock()
		}
		markDone()
		return nil
	})

	qaReq := &types.QARequest{
		Session:            session,
		Query:              query,
		AssistantMessageID: uuid.NewString(),
		UserMessageID:      uuid.NewString(),
		KnowledgeBaseIDs:   kbIDs,
		KnowledgeIDs:       req.KnowledgeIDs,
	}

	if err := h.sessionSvc.KnowledgeQA(ctx, qaReq, bus); err != nil {
		mu.Lock()
		qaErr = err
		mu.Unlock()
		markDone()
	} else {
		select {
		case <-doneCh:
		case <-ctx.Done():
			mu.Lock()
			qaErr = ctx.Err()
			mu.Unlock()
		case <-time.After(180 * time.Second):
			mu.Lock()
			qaErr = errors.New("qa timeout")
			mu.Unlock()
		}
	}

	mu.Lock()
	answer := answerBuf.String()
	finalCitations := citations
	finalErr := qaErr
	fallbackHit := isFallback
	mu.Unlock()

	if finalErr != nil && answer == "" {
		h.emitAudit(ctx, tenantID, scope, acting, "ask", kbIDs, http.StatusInternalServerError, start, finalErr)
		if req.Stream {
			writeSSE(c, "error", gin.H{"code": "QA_FAILED", "message": finalErr.Error()})
			return
		}
		writeOpenError(c, http.StatusInternalServerError, "QA_FAILED", finalErr.Error())
		return
	}

	permDenied := retrieval.PermissionDenied(ctx) && len(finalCitations) == 0
	if permDenied {
		answer = retrieval.PermissionDeniedReply
		fallbackHit = true
	} else if h.answerGuard != nil {
		if replaced, changed := h.answerGuard.Replace(answer, len(finalCitations), fallbackHit, false); changed {
			answer = replaced
			fallbackHit = true
		}
	}

	h.emitAudit(ctx, tenantID, scope, acting, "ask", kbIDs, http.StatusOK, start, nil)
	if req.Stream {
		writeSSE(c, "done", gin.H{
			"session_id":         session.ID,
			"answer":             answer,
			"citations":          finalCitations,
			"permission_denied":  permDenied,
			"fallback_triggered": fallbackHit,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"session_id":         session.ID,
			"answer":             answer,
			"citations":          finalCitations,
			"permission_denied":  permDenied,
			"fallback_triggered": fallbackHit,
		},
	})
}

func convertEventReferences(raw any) []retrievedChunk {
	out := make([]retrievedChunk, 0)
	switch v := raw.(type) {
	case []*types.SearchResult:
		for _, r := range v {
			if r == nil {
				continue
			}
			out = append(out, retrievedChunk{
				ChunkID: r.ID, KnowledgeID: r.KnowledgeID, KnowledgeTitle: r.KnowledgeTitle,
				KBID: r.KnowledgeBaseID, Score: r.Score, VectorScore: r.VectorScore, Content: r.Content, ChunkIndex: r.ChunkIndex,
			})
		}
	case types.References:
		for _, r := range v {
			if r == nil {
				continue
			}
			out = append(out, retrievedChunk{
				ChunkID: r.ID, KnowledgeID: r.KnowledgeID, KnowledgeTitle: r.KnowledgeTitle,
				KBID: r.KnowledgeBaseID, Score: r.Score, VectorScore: r.VectorScore, Content: r.Content, ChunkIndex: r.ChunkIndex,
			})
		}
	}
	return out
}

func writeSSE(c *gin.Context, eventName string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", eventName, string(raw))
	c.Writer.Flush()
}

func buildInMemoryFileHeader(filename string, content []byte) (*multipart.FileHeader, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	r := multipart.NewReader(&body, w.Boundary())
	form, err := r.ReadForm(int64(len(content)) + 4096)
	if err != nil {
		return nil, err
	}
	files := form.File["file"]
	if len(files) == 0 {
		return nil, errors.New("failed to construct multipart file header")
	}
	return files[0], nil
}

func (h *Handler) emitAudit(
	ctx context.Context,
	tenantID uint64,
	scope *types.TenantAPIKeyScope,
	actingUserID, op string,
	kbIDs []string,
	status int,
	startedAt time.Time,
	err error,
) {
	if h.auditSvc == nil {
		return
	}
	outcome := types.AuditOutcomeSuccess
	if err != nil || status >= 400 {
		outcome = types.AuditOutcomeFailed
	}
	var keyID uint64
	if scope != nil {
		keyID = scope.KeyID
	}
	details, _ := json.Marshal(map[string]any{
		"op":             op,
		"api_key_id":     keyID,
		"acting_user_id": actingUserID,
		"kb_ids":         kbIDs,
		"status":         status,
		"duration_ms":    time.Since(startedAt).Milliseconds(),
	})
	actor, _ := types.UserIDFromContext(ctx)
	_ = h.auditSvc.Log(context.WithoutCancel(ctx), &types.AuditLog{
		TenantID:    tenantID,
		ActorUserID: actor,
		Action:      types.AuditAction("openapi." + op),
		ScopeType:   "open_api",
		ScopeID:     fmt.Sprintf("key:%d", keyID),
		Outcome:     outcome,
		Details:     types.JSON(details),
	})
}

func writeOpenError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{
		"success": false,
		"error": gin.H{
			"code":    code,
			"message": message,
		},
	})
}
