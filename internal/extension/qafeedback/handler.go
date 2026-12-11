package qafeedback

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

// faqKnowledgeCreator 抽象文档入库能力，生产直接注入 interfaces.KnowledgeService。
type faqKnowledgeCreator interface {
	CreateKnowledgeFromFile(
		ctx context.Context,
		kbID string,
		file *multipart.FileHeader,
		metadata map[string]string,
		enableMultimodel *bool,
		customFileName string,
		tagIDs []string,
		channel string,
		processOverrides *types.KnowledgeProcessOverrides,
	) (*types.Knowledge, error)
}

// Handler 提供问答点赞/点踩提交、查询与坏例一键沉淀 FAQ 的 HTTP 接口。
type Handler struct {
	store     *Store
	kgCreator faqKnowledgeCreator
}

func NewHandler(store *Store, kgCreator faqKnowledgeCreator) *Handler {
	if store == nil {
		return nil
	}
	return &Handler{store: store, kgCreator: kgCreator}
}

// Submit 提交或更新单条问答的点赞/点踩评价（Viewer+ 可用）。
func (h *Handler) Submit(c *gin.Context) {
	tenantID, userID, userName := extractCaller(c)
	if tenantID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "missing tenant context"})
		return
	}
	var req SubmitRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	rec, err := h.store.UpsertFeedback(c.Request.Context(), &FeedbackRecord{
		TenantID:        tenantID,
		SessionID:       strings.TrimSpace(req.SessionID),
		MessageID:       strings.TrimSpace(req.MessageID),
		RequestID:       strings.TrimSpace(req.RequestID),
		UserID:          userID,
		UserName:        userName,
		Channel:         strings.TrimSpace(req.Channel),
		Rating:          req.Rating,
		ReasonCategory:  strings.TrimSpace(req.ReasonCategory),
		Comment:         strings.TrimSpace(req.Comment),
		QueryText:       strings.TrimSpace(req.QueryText),
		AnswerText:      strings.TrimSpace(req.AnswerText),
		KnowledgeBaseID: strings.TrimSpace(req.KnowledgeBaseID),
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rec})
}

// Mine 批量查询当前用户对一组消息的点赞/点踩状态。
func (h *Handler) Mine(c *gin.Context) {
	tenantID, userID, _ := extractCaller(c)
	if tenantID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "missing tenant context"})
		return
	}
	rawIDs := strings.TrimSpace(c.Query("message_ids"))
	var ids []string
	for _, part := range strings.Split(rawIDs, ",") {
		if p := strings.TrimSpace(part); p != "" {
			ids = append(ids, p)
		}
	}
	ratings, err := h.store.GetMineByMessageIDs(c.Request.Context(), tenantID, userID, ids)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": ratings})
}

// ListGaps 查询坏例与知识盲区台账及满意度汇总（Admin+）。
func (h *Handler) ListGaps(c *gin.Context) {
	tenantID, _, _ := extractCaller(c)
	if tenantID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "missing tenant context"})
		return
	}
	rating := c.DefaultQuery("rating", RatingDown)
	status := c.DefaultQuery("status", "all")
	category := c.DefaultQuery("category", "all")
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))

	items, stats, err := h.store.ListGaps(c.Request.Context(), tenantID, rating, status, category, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"summary": stats,
			"items":   items,
		},
	})
}

// ResolveFAQ 将指定坏例一键沉淀为标准 Markdown FAQ 文档写入目标知识库（Admin+）。
func (h *Handler) ResolveFAQ(c *gin.Context) {
	tenantID, userID, _ := extractCaller(c)
	if tenantID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "missing tenant context"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	rec, err := h.store.GetByID(c.Request.Context(), tenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "feedback record not found"})
		return
	}
	var req ResolveFAQRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	targetKBID := strings.TrimSpace(req.TargetKBID)
	question := strings.TrimSpace(req.Question)
	if question == "" {
		question = strings.TrimSpace(rec.QueryText)
	}
	answer := strings.TrimSpace(req.Answer)
	if targetKBID == "" || question == "" || answer == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "target_kb_id, question and answer are required"})
		return
	}
	if err := h.store.ValidateKBOwnership(c.Request.Context(), tenantID, targetKBID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	if h.kgCreator == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "knowledge creator unavailable"})
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "FAQ-" + sanitizeTitle(question)
	}
	fileName := title + ".md"
	mdBody := buildFAQMarkdown(title, question, answer, rec)
	fh, err := buildMultipartFileHeader(fileName, []byte(mdBody))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	meta := map[string]string{
		"source":            "qa_feedback_faq",
		"feedback_id":       rec.ID,
		"feedback_category": rec.ReasonCategory,
	}
	kg, err := h.kgCreator.CreateKnowledgeFromFile(
		c.Request.Context(), targetKBID, fh, meta, nil, fileName, nil, "qa-feedback", nil,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if err := h.store.MarkResolvedFAQ(c.Request.Context(), tenantID, rec.ID, kg.ID, targetKBID, userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"feedback_id":  rec.ID,
			"knowledge_id": kg.ID,
			"target_kb_id": targetKBID,
			"file_name":    fileName,
		},
	})
}

// UpdateStatus 忽略或重新打开坏例记录（Admin+）。
func (h *Handler) UpdateStatus(c *gin.Context) {
	tenantID, userID, _ := extractCaller(c)
	if tenantID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "missing tenant context"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	var req UpdateStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	if err := h.store.UpdateStatus(c.Request.Context(), tenantID, id, strings.TrimSpace(req.Status), userID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func extractCaller(c *gin.Context) (uint64, string, string) {
	var tenantID uint64
	if raw, ok := c.Get(types.TenantIDContextKey.String()); ok {
		if id, ok := raw.(uint64); ok {
			tenantID = id
		}
	}
	if tenantID == 0 {
		if id, ok := c.Request.Context().Value(types.TenantIDContextKey).(uint64); ok {
			tenantID = id
		}
	}
	var userID, userName string
	if uRaw, ok := c.Get(types.UserContextKey.String()); ok {
		if u, ok := uRaw.(*types.User); ok && u != nil {
			userID = u.ID
			userName = u.Username
			if userName == "" {
				userName = u.Email
			}
		}
	}
	if userID == "" {
		if u, ok := c.Request.Context().Value(types.UserContextKey).(*types.User); ok && u != nil {
			userID = u.ID
			userName = u.Username
		}
	}
	return tenantID, userID, userName
}

func buildFAQMarkdown(title, question, answer string, rec *FeedbackRecord) string {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	var b strings.Builder
	b.WriteString("# " + title + "\n\n")
	b.WriteString("- 来源：员工问答纠偏沉淀（FAQ）\n")
	b.WriteString("- 沉淀时间：" + time.Now().In(loc).Format("2006-01-02 15:04") + "\n")
	if rec != nil && rec.ReasonCategory != "" {
		b.WriteString("- 问题分类：" + rec.ReasonCategory + "\n")
	}
	b.WriteString("\n## 标准问题\n\n")
	b.WriteString(question + "\n\n")
	b.WriteString("## 标准答案\n\n")
	b.WriteString(answer + "\n")
	if rec != nil && strings.TrimSpace(rec.Comment) != "" {
		b.WriteString("\n## 补充说明（员工原反馈）\n\n")
		b.WriteString(strings.TrimSpace(rec.Comment) + "\n")
	}
	return b.String()
}

func sanitizeTitle(s string) string {
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "", "\"", "", "<", "", ">", "", "|", "_", "\n", " ", "\r", " ")
	clean := strings.TrimSpace(replacer.Replace(s))
	r := []rune(clean)
	if len(r) > 32 {
		clean = string(r[:32])
	}
	if clean == "" {
		clean = "知识补充"
	}
	return clean
}

func buildMultipartFileHeader(filename string, data []byte) (*multipart.FileHeader, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(data); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	reader := multipart.NewReader(&body, writer.Boundary())
	form, err := reader.ReadForm(int64(len(data)) + 4096)
	if err != nil {
		return nil, err
	}
	files := form.File["file"]
	if len(files) == 0 {
		return nil, fmt.Errorf("failed to construct multipart file header")
	}
	return files[0], nil
}
