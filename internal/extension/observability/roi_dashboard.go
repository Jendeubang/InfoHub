package observability

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

var (
	deptBudgetTableMu   sync.Mutex
	deptBudgetTableOnce sync.Map
)

func ensureDeptBudgetTable(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if _, ok := deptBudgetTableOnce.Load(db); ok {
		return nil
	}
	deptBudgetTableMu.Lock()
	defer deptBudgetTableMu.Unlock()
	if _, ok := deptBudgetTableOnce.Load(db); ok {
		return nil
	}
	ddl := `CREATE TABLE IF NOT EXISTS dept_token_budgets (
		tenant_id BIGINT NOT NULL,
		dept_id BIGINT NOT NULL,
		monthly_token_limit BIGINT NOT NULL DEFAULT 0,
		monthly_cost_limit_cny DOUBLE PRECISION NOT NULL DEFAULT 0,
		updated_by TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (tenant_id, dept_id)
	)`
	if err := db.Exec(ddl).Error; err != nil {
		return fmt.Errorf("ensure dept_token_budgets: %w", err)
	}
	deptBudgetTableOnce.Store(db, true)
	return nil
}

// ROIKPIs 面向老板与管理层的核心经营指标。
type ROIKPIs struct {
	Days                 int     `json:"days"`
	TotalQuestions       int     `json:"total_questions"`
	ActiveUsers          int     `json:"active_users"`
	EstimatedSavedHours  float64 `json:"estimated_saved_hours"`
	SelfServiceRate      float64 `json:"self_service_rate"`
	FeedbackTotal        int     `json:"feedback_total"`
	FeedbackResolved     int     `json:"feedback_resolved"`
	GapClosureRate       float64 `json:"gap_closure_rate"`
	TotalDocs            int     `json:"total_docs"`
	RetrievableDocs      int     `json:"retrievable_docs"`
	BlockedExpiredDocs   int     `json:"blocked_expired_docs"`
	Expiring30dDocs      int     `json:"expiring_30d_docs"`
	UnownedDocs          int     `json:"unowned_docs"`
	LexiangSyncedDocs    int     `json:"lexiang_synced_docs"`
	TotalTokens          int64   `json:"total_tokens"`
	TotalCostCNY         float64 `json:"total_cost_cny"`
	MonthlyTokens        int64   `json:"monthly_tokens"`
	MonthlyCostCNY       float64 `json:"monthly_cost_cny"`
	LatestEvalPassRate   float64 `json:"latest_eval_pass_rate"`
	LatestEvalRecallRate float64 `json:"latest_eval_recall_rate"`
	HasEvalRun           bool    `json:"has_eval_run"`
}

// DeptBudgetStat 单部门活跃度、Token 消耗与预算预警行。
type DeptBudgetStat struct {
	DeptID              int64   `json:"dept_id"`
	DeptName            string  `json:"dept_name"`
	MemberCount         int     `json:"member_count"`
	ActiveAskers        int     `json:"active_askers"`
	Questions           int     `json:"questions"`
	MonthlyTokens       int64   `json:"monthly_tokens"`
	MonthlyCostCNY      float64 `json:"monthly_cost_cny"`
	MonthlyTokenLimit   int64   `json:"monthly_token_limit"`
	MonthlyCostLimitCNY float64 `json:"monthly_cost_limit_cny"`
	UsagePercent        float64 `json:"usage_percent"`
	BudgetStatus        string  `json:"budget_status"` // "unlimited" | "ok" | "warn" | "exceeded"
}

// ROIGapItem 待处理的知识盲区摘要。
type ROIGapItem struct {
	ID        string    `json:"id"`
	QueryText string    `json:"query_text"`
	UserName  string    `json:"user_name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// ROIDocAlert 需要知识 Owner 关注的临期或无责任人文档。
type ROIDocAlert struct {
	KnowledgeID   string `json:"knowledge_id"`
	DocNo         string `json:"doc_no"`
	Title         string `json:"title"`
	OwnerName     string `json:"owner_name"`
	AlertType     string `json:"alert_type"` // "expired" | "expiring_soon" | "unowned"
	AlertLabel    string `json:"alert_label"`
	EffectiveTo   string `json:"effective_to,omitempty"`
}

// ROIOverviewResponse 老板 ROI 经营看板聚合返回。
type ROIOverviewResponse struct {
	GeneratedAt string           `json:"generated_at"`
	KPI         ROIKPIs          `json:"kpi"`
	DeptStats   []DeptBudgetStat `json:"dept_stats"`
	RecentGaps  []ROIGapItem     `json:"recent_gaps"`
	DocAlerts   []ROIDocAlert    `json:"doc_alerts"`
}

// ROIOverview GET /api/v1/ext/observability/roi-overview?days=30
func (h *Handler) ROIOverview(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	days, _ := strconv.Atoi(c.Query("days"))
	if days <= 0 || days > 365 {
		days = 30
	}
	resp, err := buildROIOverviewDB(c.Request.Context(), h.evalDB(), tid, days)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}

type upsertDeptBudgetBody struct {
	DeptID              int64   `json:"dept_id" binding:"required"`
	MonthlyTokenLimit   int64   `json:"monthly_token_limit"`
	MonthlyCostLimitCNY float64 `json:"monthly_cost_limit_cny"`
}

// UpsertDeptBudget PUT /api/v1/ext/observability/dept-budgets
func (h *Handler) UpsertDeptBudget(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body upsertDeptBudgetBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "dept_id is required"})
		return
	}
	if body.MonthlyTokenLimit < 0 {
		body.MonthlyTokenLimit = 0
	}
	if body.MonthlyCostLimitCNY < 0 {
		body.MonthlyCostLimitCNY = 0
	}
	db := h.evalDB()
	if err := ensureDeptBudgetTable(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	actor, _ := types.UserIDFromContext(c.Request.Context())
	if err := upsertDeptBudgetDB(c.Request.Context(), db, tid, body.DeptID, body.MonthlyTokenLimit, body.MonthlyCostLimitCNY, actor); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func upsertDeptBudgetDB(ctx context.Context, db *gorm.DB, tid uint64, deptID, tokenLimit int64, costLimit float64, actor string) error {
	if err := ensureDeptBudgetTable(db); err != nil {
		return err
	}
	now := time.Now().UTC()
	var cnt int64
	_ = db.WithContext(ctx).Table("dept_token_budgets").
		Where("tenant_id = ? AND dept_id = ?", tid, deptID).Count(&cnt).Error
	if cnt > 0 {
		return db.WithContext(ctx).Table("dept_token_budgets").
			Where("tenant_id = ? AND dept_id = ?", tid, deptID).
			Updates(map[string]any{
				"monthly_token_limit":    tokenLimit,
				"monthly_cost_limit_cny": costLimit,
				"updated_by":             actor,
				"updated_at":             now,
			}).Error
	}
	return db.WithContext(ctx).Table("dept_token_budgets").Create(&map[string]any{
		"tenant_id":              tid,
		"dept_id":                deptID,
		"monthly_token_limit":    tokenLimit,
		"monthly_cost_limit_cny": costLimit,
		"updated_by":             actor,
		"updated_at":             now,
	}).Error
}

func buildROIOverviewDB(ctx context.Context, db *gorm.DB, tid uint64, days int) (*ROIOverviewResponse, error) {
	now := time.Now()
	since := now.AddDate(0, 0, -days)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())

	kpi := ROIKPIs{Days: days}
	deptStats := make([]DeptBudgetStat, 0)
	recentGaps := make([]ROIGapItem, 0)
	docAlerts := make([]ROIDocAlert, 0)

	if db == nil {
		return &ROIOverviewResponse{
			GeneratedAt: now.Format(time.RFC3339),
			KPI:         kpi,
			DeptStats:   deptStats,
			RecentGaps:  recentGaps,
			DocAlerts:   docAlerts,
		}, nil
	}

	_ = ensureDeptBudgetTable(db)

	// 1. 问答量、活跃用户、Token 与成本（从 observability_traces 聚合，兼容未产生记录时的空态）
	activeUserSet := make(map[string]bool)
	userMonthTokens := make(map[string]int64)
	userMonthCost := make(map[string]float64)
	userMonthQuestions := make(map[string]int)
	if db.Migrator().HasTable("observability_traces") {
		var trows []struct {
			UserID           string    `gorm:"column:user_id"`
			PromptTokens     int64     `gorm:"column:prompt_tokens"`
			CompletionTokens int64     `gorm:"column:completion_tokens"`
			CostCNY          float64   `gorm:"column:cost_cny"`
			Status           string    `gorm:"column:status"`
			StartedAt        time.Time `gorm:"column:started_at"`
		}
		_ = db.WithContext(ctx).Table("observability_traces").
			Where("tenant_id = ? AND started_at >= ?", tid, since).
			Select("user_id, prompt_tokens, completion_tokens, cost_cny, status, started_at").
			Scan(&trows).Error
		for _, r := range trows {
			kpi.TotalQuestions++
			toks := r.PromptTokens + r.CompletionTokens
			kpi.TotalTokens += toks
			kpi.TotalCostCNY += r.CostCNY
			uid := strings.TrimSpace(r.UserID)
			if uid != "" {
				activeUserSet[uid] = true
			}
		}

		// 独立按自然月起点统计月度预算消耗，彻底解耦 days 筛选窗口（避免月末切 days=7 截断月预算告警）。
		var mrows []struct {
			UserID           string  `gorm:"column:user_id"`
			PromptTokens     int64   `gorm:"column:prompt_tokens"`
			CompletionTokens int64   `gorm:"column:completion_tokens"`
			CostCNY          float64 `gorm:"column:cost_cny"`
		}
		_ = db.WithContext(ctx).Table("observability_traces").
			Where("tenant_id = ? AND started_at >= ?", tid, monthStart).
			Select("user_id, prompt_tokens, completion_tokens, cost_cny").
			Scan(&mrows).Error
		for _, r := range mrows {
			toks := r.PromptTokens + r.CompletionTokens
			kpi.MonthlyTokens += toks
			kpi.MonthlyCostCNY += r.CostCNY
			uid := strings.TrimSpace(r.UserID)
			if uid != "" {
				userMonthTokens[uid] += toks
				userMonthCost[uid] += r.CostCNY
				userMonthQuestions[uid]++
			}
		}
	}
	kpi.ActiveUsers = len(activeUserSet)
	kpi.TotalCostCNY = math.Round(kpi.TotalCostCNY*10000) / 10000
	kpi.MonthlyCostCNY = math.Round(kpi.MonthlyCostCNY*10000) / 10000

	// 2. 反馈盲区与自助解决率
	negativeCount := 0
	if db.Migrator().HasTable("qa_feedback_records") {
		var frows []struct {
			ID        string    `gorm:"column:id"`
			QueryText string    `gorm:"column:query_text"`
			UserName  string    `gorm:"column:user_name"`
			Rating    string    `gorm:"column:rating"`
			Status    string    `gorm:"column:status"`
			CreatedAt time.Time `gorm:"column:created_at"`
		}
		_ = db.WithContext(ctx).Table("qa_feedback_records").
			Where("tenant_id = ? AND created_at >= ?", tid, since).
			Order("created_at DESC").
			Select("id, query_text, user_name, rating, status, created_at").
			Scan(&frows).Error
		for _, f := range frows {
			isNeg := f.Rating == "down" || f.Rating == "negative" || f.Rating == "dislike"
			if isNeg {
				negativeCount++
				kpi.FeedbackTotal++
			}
			isClosed := f.Status == "resolved" || f.Status == "closed" || f.Status == "resolved_faq"
			if isNeg {
				if isClosed {
					kpi.FeedbackResolved++
				} else if len(recentGaps) < 8 {
					recentGaps = append(recentGaps, ROIGapItem{
						ID:        f.ID,
						QueryText: f.QueryText,
						UserName:  f.UserName,
						Status:    f.Status,
						CreatedAt: f.CreatedAt,
					})
				}
			}
		}
	}
	if kpi.FeedbackTotal > 0 {
		kpi.GapClosureRate = round4(float64(kpi.FeedbackResolved) / float64(kpi.FeedbackTotal))
	} else {
		kpi.GapClosureRate = 1.0
	}
	if kpi.TotalQuestions > 0 {
		solved := kpi.TotalQuestions - negativeCount
		if solved < 0 {
			solved = 0
		}
		kpi.SelfServiceRate = round4(float64(solved) / float64(kpi.TotalQuestions))
		// 按每次自助问答平均节省员工查资料/找人询问 6 分钟（0.1 小时）折算
		kpi.EstimatedSavedHours = math.Round(float64(solved)*0.1*10) / 10
	}

	// 3. 知识资产健康度（总文档、生效可检索、已自动退出检索、30天内临期、无 Owner 文档、乐享已同步数）
	ownerMap := make(map[string]string)
	if db.Migrator().HasTable("doc_owner_assignments") {
		var orows []struct {
			KnowledgeID string `gorm:"column:knowledge_id"`
			OwnerName   string `gorm:"column:owner_name"`
		}
		_ = db.WithContext(ctx).Table("doc_owner_assignments").
			Where("tenant_id = ?", tid).
			Select("knowledge_id, owner_name").
			Scan(&orows).Error
		for _, o := range orows {
			ownerMap[o.KnowledgeID] = strings.TrimSpace(o.OwnerName)
		}
	}
	type lcEntry struct {
		KnowledgeID   string
		DocNo         string
		Status        string
		EffectiveFrom *time.Time
		EffectiveTo   *time.Time
	}
	lcMap := make(map[string]lcEntry)
	if db.Migrator().HasTable("doc_lifecycle") {
		var lrows []struct {
			KnowledgeID   string     `gorm:"column:knowledge_id"`
			DocNo         string     `gorm:"column:doc_no"`
			Status        string     `gorm:"column:status"`
			EffectiveFrom *time.Time `gorm:"column:effective_from"`
			EffectiveTo   *time.Time `gorm:"column:effective_to"`
		}
		_ = db.WithContext(ctx).Table("doc_lifecycle").
			Where("tenant_id = ?", tid).
			Select("knowledge_id, doc_no, status, effective_from, effective_to").
			Scan(&lrows).Error
		for _, l := range lrows {
			lcMap[l.KnowledgeID] = lcEntry{
				KnowledgeID:   l.KnowledgeID,
				DocNo:         l.DocNo,
				Status:        l.Status,
				EffectiveFrom: l.EffectiveFrom,
				EffectiveTo:   l.EffectiveTo,
			}
		}
	}

	if db.Migrator().HasTable("knowledges") {
		var docs []struct {
			ID       string `gorm:"column:id"`
			Title    string `gorm:"column:title"`
			FileName string `gorm:"column:file_name"`
		}
		_ = db.WithContext(ctx).Table("knowledges").
			Where("tenant_id = ? AND deleted_at IS NULL", tid).
			Select("id, title, file_name").
			Scan(&docs).Error
		kpi.TotalDocs = len(docs)
		for _, d := range docs {
			title := strings.TrimSpace(d.Title)
			if title == "" {
				title = strings.TrimSpace(d.FileName)
			}
			owner := ownerMap[d.ID]
			if owner == "" {
				kpi.UnownedDocs++
			}
			if lr, hasLC := lcMap[d.ID]; hasLC {
				if !isLifecycleRetrievable(lr.Status, lr.EffectiveFrom, lr.EffectiveTo, now) {
					kpi.BlockedExpiredDocs++
					if len(docAlerts) < 10 {
						eff := ""
						if lr.EffectiveTo != nil {
							eff = lr.EffectiveTo.Format("2006-01-02")
						}
						docAlerts = append(docAlerts, ROIDocAlert{
							KnowledgeID: d.ID,
							DocNo:       lr.DocNo,
							Title:       title,
							OwnerName:   owner,
							AlertType:   "expired",
							AlertLabel:  "已自动退出检索",
							EffectiveTo: eff,
						})
					}
				} else {
					kpi.RetrievableDocs++
					if isLifecycleExpiringSoon(lr.Status, lr.EffectiveTo, now, 30*24*time.Hour) {
						kpi.Expiring30dDocs++
						if len(docAlerts) < 10 {
							eff := ""
							if lr.EffectiveTo != nil {
								eff = lr.EffectiveTo.Format("2006-01-02")
							}
							docAlerts = append(docAlerts, ROIDocAlert{
								KnowledgeID: d.ID,
								DocNo:       lr.DocNo,
								Title:       title,
								OwnerName:   owner,
								AlertType:   "expiring_soon",
								AlertLabel:  "30天内临期需复审",
								EffectiveTo: eff,
							})
						}
					}
				}
			} else {
				kpi.RetrievableDocs++
			}
		}
	}

	if db.Migrator().HasTable("sync_state") {
		var syncedCnt int64
		_ = db.WithContext(ctx).Table("sync_state").
			Where("tenant_id = ? AND state = ? AND deleted_at IS NULL", tid, "synced").
			Count(&syncedCnt).Error
		kpi.LexiangSyncedDocs = int(syncedCnt)
	}

	// 4. 最新一次评测成绩（联动第 3 步验收中心）
	if db.Migrator().HasTable("eval_benchmark_runs") {
		if runs, err := listEvalRunsDB(ctx, db, tid, "", 1, false); err == nil && len(runs) > 0 {
			kpi.HasEvalRun = true
			kpi.LatestEvalPassRate = runs[0].PassRate
			kpi.LatestEvalRecallRate = runs[0].RecallRate
		}
	}

	// 5. 各部门活跃度与月度 Token 预算预警
	budgetByDept := make(map[int64]struct {
		tok  int64
		cost float64
	})
	if db.Migrator().HasTable("dept_token_budgets") {
		var brows []struct {
			DeptID              int64   `gorm:"column:dept_id"`
			MonthlyTokenLimit   int64   `gorm:"column:monthly_token_limit"`
			MonthlyCostLimitCNY float64 `gorm:"column:monthly_cost_limit_cny"`
		}
		_ = db.WithContext(ctx).Table("dept_token_budgets").
			Where("tenant_id = ?", tid).
			Select("dept_id, monthly_token_limit, monthly_cost_limit_cny").
			Scan(&brows).Error
		for _, b := range brows {
			budgetByDept[b.DeptID] = struct {
				tok  int64
				cost float64
			}{tok: b.MonthlyTokenLimit, cost: b.MonthlyCostLimitCNY}
		}
	}

	if db.Migrator().HasTable("wecom_department") {
		var depts []struct {
			DeptID int64  `gorm:"column:dept_id"`
			Name   string `gorm:"column:name"`
		}
		_ = db.WithContext(ctx).Table("wecom_department").Order("dept_id ASC").Select("dept_id, name").Scan(&depts).Error

		type memberRef struct {
			wecomID string
			localID string
		}
		deptMembers := make(map[int64][]memberRef)
		if db.Migrator().HasTable("user_dept_map") && db.Migrator().HasTable("wecom_user") {
			var mrows []struct {
				DeptID      int64   `gorm:"column:dept_id"`
				UserID      string  `gorm:"column:userid"`
				LocalUserID *string `gorm:"column:local_user_id"`
			}
			_ = db.WithContext(ctx).Table("user_dept_map m").
				Joins("JOIN wecom_user u ON u.id = m.user_id").
				Where("u.status = ? AND u.deleted_at IS NULL", "active").
				Select("m.dept_id, u.userid, u.local_user_id").
				Scan(&mrows).Error
			for _, m := range mrows {
				lid := ""
				if m.LocalUserID != nil {
					lid = strings.TrimSpace(*m.LocalUserID)
				}
				deptMembers[m.DeptID] = append(deptMembers[m.DeptID], memberRef{wecomID: m.UserID, localID: lid})
			}
		}

		matchedUIDs := make(map[string]bool)
		for _, d := range depts {
			members := deptMembers[d.DeptID]
			stat := DeptBudgetStat{
				DeptID:      d.DeptID,
				DeptName:    d.Name,
				MemberCount: len(members),
			}
			seenUID := make(map[string]bool)
			for _, mem := range members {
				keys := []string{mem.wecomID}
				if mem.localID != "" && mem.localID != mem.wecomID {
					keys = append(keys, mem.localID)
				}
				activeFlag := false
				for _, k := range keys {
					if k == "" || seenUID[k] {
						continue
					}
					seenUID[k] = true
					matchedUIDs[k] = true
					if q := userMonthQuestions[k]; q > 0 {
						stat.Questions += q
						stat.MonthlyTokens += userMonthTokens[k]
						stat.MonthlyCostCNY += userMonthCost[k]
						activeFlag = true
					}
				}
				if activeFlag {
					stat.ActiveAskers++
				}
			}
			stat.MonthlyCostCNY = math.Round(stat.MonthlyCostCNY*10000) / 10000
			if b, ok := budgetByDept[d.DeptID]; ok {
				stat.MonthlyTokenLimit = b.tok
				stat.MonthlyCostLimitCNY = b.cost
			}
			stat.BudgetStatus, stat.UsagePercent = computeBudgetStatus(stat.MonthlyTokens, stat.MonthlyTokenLimit, stat.MonthlyCostCNY, stat.MonthlyCostLimitCNY)
			deptStats = append(deptStats, stat)
		}

		// 兜底汇总未归属任何企微部门的活跃账号（如本地管理员、未绑定企微或 MCP 默认账号），保持当月口径对齐。
		var unmapped DeptBudgetStat
		for uid, q := range userMonthQuestions {
			if q <= 0 || matchedUIDs[uid] {
				continue
			}
			unmapped.ActiveAskers++
			unmapped.Questions += q
			unmapped.MonthlyTokens += userMonthTokens[uid]
			unmapped.MonthlyCostCNY += userMonthCost[uid]
		}
		if unmapped.Questions > 0 {
			unmapped.DeptID = 0
			unmapped.DeptName = "未归属部门（本地/MCP）"
			unmapped.MonthlyCostCNY = math.Round(unmapped.MonthlyCostCNY*10000) / 10000
			unmapped.BudgetStatus = "unlimited"
			deptStats = append(deptStats, unmapped)
		}
		sort.SliceStable(deptStats, func(i, j int) bool {
			if deptStats[i].Questions != deptStats[j].Questions {
				return deptStats[i].Questions > deptStats[j].Questions
			}
			return deptStats[i].MemberCount > deptStats[j].MemberCount
		})
	}

	return &ROIOverviewResponse{
		GeneratedAt: now.Format(time.RFC3339),
		KPI:         kpi,
		DeptStats:   deptStats,
		RecentGaps:  recentGaps,
		DocAlerts:   docAlerts,
	}, nil
}

func computeBudgetStatus(tokens, tokenLimit int64, cost, costLimit float64) (string, float64) {
	if tokenLimit <= 0 && costLimit <= 0 {
		return "unlimited", 0
	}
	pct := 0.0
	if tokenLimit > 0 {
		pct = float64(tokens) / float64(tokenLimit) * 100
	}
	if costLimit > 0 {
		cPct := cost / costLimit * 100
		if cPct > pct {
			pct = cPct
		}
	}
	pct = math.Round(pct*10) / 10
	switch {
	case pct >= 100:
		return "exceeded", pct
	case pct >= 80:
		return "warn", pct
	default:
		return "ok", pct
	}
}
