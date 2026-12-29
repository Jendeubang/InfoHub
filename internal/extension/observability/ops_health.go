package observability

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	opsHealthDefaultDays = 7
	opsHealthMaxDays     = 90
	tlsCacheTTL          = 10 * time.Minute
	tlsDialTimeout       = 3 * time.Second
)

// SlowTraceItem 展示单条高耗时或异常链路摘要（供前端点击直接打开 Trace 详情）。
type SlowTraceItem struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	DurationMS int64     `json:"duration_ms"`
	Status     string    `json:"status"`
	ErrorCount int       `json:"error_count"`
	Models     []string  `json:"models,omitempty"`
	StartedAt  time.Time `json:"started_at"`
}

// TraceSLA 汇总指定天数内的问答链路响应 SLA 与报错率。
type TraceSLA struct {
	Days        int             `json:"days"`
	TotalTraces int             `json:"total_traces"`
	ErrorTraces int             `json:"error_traces"`
	ErrorRate   float64         `json:"error_rate"`
	AvgMS       int64           `json:"avg_ms"`
	P50MS       int64           `json:"p50_ms"`
	P95MS       int64           `json:"p95_ms"`
	P99MS       int64           `json:"p99_ms"`
	SlowTraces  []SlowTraceItem `json:"slow_traces"`
}

// SlowQueryItem 表示 PostgreSQL 当前执行耗时超过 3 秒的活跃查询（已截断）。
type SlowQueryItem struct {
	PID         int     `json:"pid"`
	State       string  `json:"state"`
	DurationSec float64 `json:"duration_sec"`
	Query       string  `json:"query"`
}

// TableStatItem 表示单张核心业务表的估算行数与磁盘占用。
type TableStatItem struct {
	TableName  string `json:"table_name"`
	Label      string `json:"label"`
	RowCount   int64  `json:"row_count"`
	TotalBytes int64  `json:"total_bytes"`
}

// DatabaseHealth 反映数据库体积、连接池、缓存命中率与核心表分布。
type DatabaseHealth struct {
	Driver             string          `json:"driver"`
	DBSizeBytes        int64           `json:"db_size_bytes"`
	ActiveConnections  int             `json:"active_connections"`
	IdleConnections    int             `json:"idle_connections"`
	MaxConnections     int             `json:"max_connections"`
	ConnectionUsagePct float64         `json:"connection_usage_pct"`
	CacheHitRatio      float64         `json:"cache_hit_ratio"`
	SlowQueries        []SlowQueryItem `json:"slow_queries"`
	TableStats         []TableStatItem `json:"table_stats"`
}

// TLSHealth 表示对外 HTTPS 证书有效期巡检结果。
type TLSHealth struct {
	Target   string     `json:"target,omitempty"`
	Subject  string     `json:"subject,omitempty"`
	Issuer   string     `json:"issuer,omitempty"`
	NotAfter *time.Time `json:"not_after,omitempty"`
	DaysLeft int        `json:"days_left"`
	Status   string     `json:"status"` // ok | warning | critical | unconfigured | error
	Error    string     `json:"error,omitempty"`
}

// BackupHealth 反映宿主机定时全量备份最近状态。
type BackupHealth struct {
	Status         string           `json:"status"` // ok | stale | host_managed | error
	BackupDir      string           `json:"backup_dir,omitempty"`
	SnapshotName   string           `json:"snapshot_name,omitempty"`
	CreatedAt      *time.Time       `json:"created_at,omitempty"`
	AgeHours       float64          `json:"age_hours"`
	DataFilesCount int              `json:"data_files_count"`
	TableCounts    map[string]int64 `json:"table_counts,omitempty"`
	DrillCommand   string           `json:"drill_command"`
	Message        string           `json:"message,omitempty"`
}

// GovernanceSummary 汇总文档解析失败与 RAG 定时回归状态。
type GovernanceSummary struct {
	FailedDocsCount        int        `json:"failed_docs_count"`
	TotalDocsCount         int        `json:"total_docs_count"`
	OCRImageDocsCount      int        `json:"ocr_image_docs_count"`
	ActiveEvalSchedules    int        `json:"active_eval_schedules"`
	RegressedEvalSchedules int        `json:"regressed_eval_schedules"`
	LatestEvalPassRate     float64    `json:"latest_eval_pass_rate"`
	LatestEvalSuite        string     `json:"latest_eval_suite,omitempty"`
	LatestEvalAt           *time.Time `json:"latest_eval_at,omitempty"`
	HasEvalRun             bool       `json:"has_eval_run"`
}

// OpsHealthOverview 聚合业务可观测性进阶全景。
type OpsHealthOverview struct {
	GeneratedAt time.Time         `json:"generated_at"`
	TraceSLA    TraceSLA          `json:"trace_sla"`
	Database    DatabaseHealth    `json:"database"`
	TLS         TLSHealth         `json:"tls"`
	Backup      BackupHealth      `json:"backup"`
	Governance  GovernanceSummary `json:"governance"`
}

var (
	tlsCacheMu       sync.Mutex
	tlsCacheTarget   string
	tlsCacheAt       time.Time
	tlsCacheSnapshot TLSHealth
)

// OpsHealth GET /api/v1/ext/observability/ops-health?days=7
func (h *Handler) OpsHealth(c *gin.Context) {
	tenantID, ok := resolveScopeTenant(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	days, _ := strconv.Atoi(c.Query("days"))
	if days <= 0 {
		days = opsHealthDefaultDays
	}
	if days > opsHealthMaxDays {
		days = opsHealthMaxDays
	}
	db := h.evalDB()
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "database not configured"})
		return
	}
	overview := BuildOpsHealthOverview(c.Request.Context(), db, tenantID, days)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": overview})
}

// BuildOpsHealthOverview 构建指定租户（0 表示全局系统管理员视角）的运维与数据库健康概览。
func BuildOpsHealthOverview(ctx context.Context, db *gorm.DB, tenantID uint64, days int) OpsHealthOverview {
	if days <= 0 {
		days = opsHealthDefaultDays
	}
	includeGlobal := tenantID == 0 || types.IsSystemAdminFromContext(ctx)
	return OpsHealthOverview{
		GeneratedAt: time.Now().UTC(),
		TraceSLA:    computeTraceSLA(ctx, db, tenantID, days),
		Database:    inspectDatabaseHealth(ctx, db, tenantID, includeGlobal),
		TLS:         inspectTLSHealthCached(ctx, resolveConfiguredTLSAddr()),
		Backup:      inspectBackupHealth(os.Getenv("INFOHUB_BACKUP_DIR")),
		Governance:  inspectGovernanceSummary(ctx, db, tenantID),
	}
}

func computeTraceSLA(ctx context.Context, db *gorm.DB, tenantID uint64, days int) TraceSLA {
	sla := TraceSLA{Days: days, SlowTraces: []SlowTraceItem{}}
	if db == nil || !db.Migrator().HasTable("observability_traces") {
		return sla
	}
	since := time.Now().UTC().AddDate(0, 0, -days)
	var rows []struct {
		ID         string    `gorm:"column:id"`
		UserID     string    `gorm:"column:user_id"`
		DurationMS int64     `gorm:"column:duration_ms"`
		Status     string    `gorm:"column:status"`
		ErrorCount int       `gorm:"column:error_count"`
		ModelsJSON string    `gorm:"column:models"`
		StartedAt  time.Time `gorm:"column:started_at"`
	}
	q := db.WithContext(ctx).Table("observability_traces").
		Select("id, user_id, duration_ms, status, error_count, models, started_at").
		Where("started_at >= ?", since)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if err := q.Order("started_at DESC").Limit(2000).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return sla
	}

	durations := make([]int64, 0, len(rows))
	var sum int64
	errCnt := 0
	slowCandidates := make([]SlowTraceItem, 0, len(rows))
	for _, r := range rows {
		if r.DurationMS >= 0 {
			durations = append(durations, r.DurationMS)
			sum += r.DurationMS
		}
		if r.ErrorCount > 0 || strings.EqualFold(r.Status, "failed") || strings.EqualFold(r.Status, "error") {
			errCnt++
		}
		var models []string
		_ = json.Unmarshal([]byte(r.ModelsJSON), &models)
		slowCandidates = append(slowCandidates, SlowTraceItem{
			ID:         r.ID,
			UserID:     r.UserID,
			DurationMS: r.DurationMS,
			Status:     r.Status,
			ErrorCount: r.ErrorCount,
			Models:     models,
			StartedAt:  r.StartedAt,
		})
	}
	sort.Slice(slowCandidates, func(i, j int) bool {
		return slowCandidates[i].DurationMS > slowCandidates[j].DurationMS
	})
	if len(slowCandidates) > 10 {
		slowCandidates = slowCandidates[:10]
	}

	sla.TotalTraces = len(rows)
	sla.ErrorTraces = errCnt
	sla.ErrorRate = round4(float64(errCnt) / float64(len(rows)))
	if len(durations) > 0 {
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		sla.AvgMS = sum / int64(len(durations))
		sla.P50MS = percentileInt64(durations, 50)
		sla.P95MS = percentileInt64(durations, 95)
		sla.P99MS = percentileInt64(durations, 99)
	}
	sla.SlowTraces = slowCandidates
	return sla
}

func percentileInt64(sorted []int64, pct float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil((pct/100.0)*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// 固定白名单核心业务表静态统计 SQL（严禁动态拼接表名到 Raw/Exec）。
var coreTableStaticSpecs = []struct {
	name         string
	label        string
	sql          string
	tenantSQL    string
	hasTenantCol bool
}{
	{"knowledges", "知识库文档", "SELECT COUNT(*) FROM knowledges", "SELECT COUNT(*) FROM knowledges WHERE tenant_id = ?", true},
	{"chunks", "文档切片", "SELECT COUNT(*) FROM chunks", "SELECT COUNT(*) FROM chunks WHERE tenant_id = ?", true},
	{"embeddings", "向量索引", "SELECT COUNT(*) FROM embeddings", "", false},
	{"observability_traces", "问答链路 Trace", "SELECT COUNT(*) FROM observability_traces", "SELECT COUNT(*) FROM observability_traces WHERE tenant_id = ?", true},
	{"qa_feedback_records", "问答反馈与盲区", "SELECT COUNT(*) FROM qa_feedback_records", "SELECT COUNT(*) FROM qa_feedback_records WHERE tenant_id = ?", true},
	{"chat_capture_candidates", "群聊沉淀候选", "SELECT COUNT(*) FROM chat_capture_candidates", "SELECT COUNT(*) FROM chat_capture_candidates WHERE tenant_id = ?", true},
	{"eval_benchmark_runs", "RAG 评测跑批", "SELECT COUNT(*) FROM eval_benchmark_runs", "SELECT COUNT(*) FROM eval_benchmark_runs WHERE tenant_id = ?", true},
	{"audit_logs", "安全审计日志", "SELECT COUNT(*) FROM audit_logs", "SELECT COUNT(*) FROM audit_logs WHERE tenant_id = ?", true},
}

func inspectDatabaseHealth(ctx context.Context, db *gorm.DB, tenantID uint64, includeGlobal bool) DatabaseHealth {
	h := DatabaseHealth{
		Driver:      "unknown",
		SlowQueries: []SlowQueryItem{},
		TableStats:  []TableStatItem{},
	}
	if db == nil {
		return h
	}
	h.Driver = db.Dialector.Name()

	pgSizes := map[string]int64{}
	if h.Driver == "postgres" && includeGlobal {
		_ = db.WithContext(ctx).Raw("SELECT pg_database_size(current_database())").Scan(&h.DBSizeBytes).Error

		var maxConnsStr string
		if err := db.WithContext(ctx).Raw("SHOW max_connections").Scan(&maxConnsStr).Error; err == nil {
			h.MaxConnections, _ = strconv.Atoi(strings.TrimSpace(maxConnsStr))
		}
		var connRows []struct {
			State string `gorm:"column:state"`
			Cnt   int    `gorm:"column:cnt"`
		}
		if err := db.WithContext(ctx).Raw(
			"SELECT COALESCE(state, 'unknown') AS state, COUNT(*) AS cnt FROM pg_stat_activity WHERE datname = current_database() GROUP BY state",
		).Scan(&connRows).Error; err == nil {
			for _, r := range connRows {
				if r.State == "active" {
					h.ActiveConnections += r.Cnt
				} else {
					h.IdleConnections += r.Cnt
				}
			}
			total := h.ActiveConnections + h.IdleConnections
			if h.MaxConnections > 0 {
				h.ConnectionUsagePct = round4(float64(total) / float64(h.MaxConnections) * 100)
			}
		}

		var cacheRatio float64
		if err := db.WithContext(ctx).Raw(
			"SELECT CASE WHEN (blks_hit + blks_read) > 0 THEN ROUND(blks_hit::numeric / (blks_hit + blks_read), 4) ELSE 1 END FROM pg_stat_database WHERE datname = current_database()",
		).Scan(&cacheRatio).Error; err == nil {
			h.CacheHitRatio = cacheRatio
		}

		// 仅系统管理员可见全库活跃慢查询 SQL 原文，避免普通租户管理员窥探他租户查询。
		var slowRows []struct {
			PID         int     `gorm:"column:pid"`
			State       string  `gorm:"column:state"`
			DurationSec float64 `gorm:"column:duration_sec"`
			Query       string  `gorm:"column:query"`
		}
		if err := db.WithContext(ctx).Raw(
			"SELECT pid, COALESCE(state, '') AS state, EXTRACT(EPOCH FROM (now() - query_start)) AS duration_sec, LEFT(query, 240) AS query FROM pg_stat_activity WHERE datname = current_database() AND state = 'active' AND pid <> pg_backend_pid() AND now() - query_start > interval '3 seconds' ORDER BY duration_sec DESC LIMIT 10",
		).Scan(&slowRows).Error; err == nil {
			for _, r := range slowRows {
				h.SlowQueries = append(h.SlowQueries, SlowQueryItem{
					PID:         r.PID,
					State:       r.State,
					DurationSec: math.Round(r.DurationSec*100) / 100,
					Query:       strings.Join(strings.Fields(r.Query), " "),
				})
			}
		}

		var sizeRows []struct {
			RelName    string `gorm:"column:relname"`
			TotalBytes int64  `gorm:"column:total_bytes"`
		}
		if err := db.WithContext(ctx).Raw(
			"SELECT relname, pg_total_relation_size(relid) AS total_bytes FROM pg_catalog.pg_statio_user_tables WHERE relname IN ('knowledges','chunks','embeddings','observability_traces','qa_feedback_records','chat_capture_candidates','eval_benchmark_runs','audit_logs')",
		).Scan(&sizeRows).Error; err == nil {
			for _, sr := range sizeRows {
				pgSizes[sr.RelName] = sr.TotalBytes
			}
		}
	}

	for _, spec := range coreTableStaticSpecs {
		if !db.Migrator().HasTable(spec.name) {
			continue
		}
		var cnt int64
		if includeGlobal {
			_ = db.WithContext(ctx).Raw(spec.sql).Scan(&cnt).Error
		} else {
			if !spec.hasTenantCol || !db.Migrator().HasColumn(spec.name, "tenant_id") {
				continue
			}
			_ = db.WithContext(ctx).Raw(spec.tenantSQL, tenantID).Scan(&cnt).Error
		}
		h.TableStats = append(h.TableStats, TableStatItem{
			TableName:  spec.name,
			Label:      spec.label,
			RowCount:   cnt,
			TotalBytes: pgSizes[spec.name],
		})
	}
	return h
}

func resolveConfiguredTLSAddr() string {
	if addr := strings.TrimSpace(os.Getenv("INFOHUB_TLS_CHECK_ADDR")); addr != "" {
		return normalizeTLSAddr(addr)
	}
	for _, envKey := range []string{"FRONTEND_BASE_URL", "APP_EXTERNAL_URL"} {
		raw := strings.TrimSpace(os.Getenv(envKey))
		if strings.HasPrefix(strings.ToLower(raw), "https://") {
			if u, err := url.Parse(raw); err == nil && u.Host != "" {
				return normalizeTLSAddr(u.Host)
			}
		}
	}
	return ""
}

func normalizeTLSAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(s), "https://") || strings.HasPrefix(strings.ToLower(s), "http://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			s = u.Host
		}
	}
	if _, _, err := net.SplitHostPort(s); err != nil {
		return net.JoinHostPort(s, "443")
	}
	return s
}

func inspectTLSHealthCached(ctx context.Context, target string) TLSHealth {
	if strings.TrimSpace(target) == "" {
		return TLSHealth{Status: "unconfigured"}
	}
	tlsCacheMu.Lock()
	if tlsCacheTarget == target && time.Since(tlsCacheAt) < tlsCacheTTL {
		cached := tlsCacheSnapshot
		tlsCacheMu.Unlock()
		return cached
	}
	tlsCacheMu.Unlock()

	fresh := ProbeTLSHealth(ctx, target, false)
	tlsCacheMu.Lock()
	tlsCacheTarget = target
	tlsCacheAt = time.Now()
	tlsCacheSnapshot = fresh
	tlsCacheMu.Unlock()
	return fresh
}

// ProbeTLSHealth 通过 TLS 握手读取目标站点叶证书有效期。
func ProbeTLSHealth(ctx context.Context, target string, insecureSkipVerify bool) TLSHealth {
	addr := normalizeTLSAddr(target)
	res := TLSHealth{Target: addr, Status: "error"}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		res.Error = fmt.Sprintf("invalid tls address: %v", err)
		return res
	}
	dialCtx, cancel := context.WithTimeout(ctx, tlsDialTimeout)
	defer cancel()

	dialer := &tls.Dialer{
		Config: &tls.Config{
			ServerName:         host,
			InsecureSkipVerify: insecureSkipVerify, //nolint:gosec // 仅测试自签证书时显式传入 true
		},
	}
	conn, err := dialer.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer conn.Close()

	tc, ok := conn.(*tls.Conn)
	if !ok {
		res.Error = "unexpected non-tls connection"
		return res
	}
	state := tc.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		res.Error = "peer presented no certificates"
		return res
	}
	leaf := state.PeerCertificates[0]
	notAfter := leaf.NotAfter.UTC()
	daysLeft := int(math.Floor(time.Until(notAfter).Hours() / 24))
	status := "ok"
	if daysLeft <= 14 {
		status = "critical"
	} else if daysLeft <= 30 {
		status = "warning"
	}
	return TLSHealth{
		Target:   addr,
		Subject:  leaf.Subject.CommonName,
		Issuer:   leaf.Issuer.CommonName,
		NotAfter: &notAfter,
		DaysLeft: daysLeft,
		Status:   status,
	}
}

func inspectBackupHealth(backupDir string) BackupHealth {
	dir := strings.TrimSpace(backupDir)
	if dir == "" {
		dir = "/var/backups/infohub"
	}
	drillCmd := fmt.Sprintf("./scripts/restore_all.sh --backup-dir %s/<snapshot> --drill-only", dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return BackupHealth{
			Status:       "host_managed",
			BackupDir:    dir,
			DrillCommand: drillCmd,
			Message:      "宿主机托管备份目录未挂载进容器，可通过服务器 crontab 查看 backup_all.sh 日志。",
		}
	}

	var snapshots []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "backup-") {
			snapshots = append(snapshots, e.Name())
		}
	}
	if len(snapshots) == 0 {
		return BackupHealth{
			Status:       "stale",
			BackupDir:    dir,
			DrillCommand: drillCmd,
			Message:      "备份目录存在但尚未发现任何 backup-* 快照。",
		}
	}
	sort.Strings(snapshots)
	latest := snapshots[len(snapshots)-1]
	manifestPath := filepath.Join(dir, latest, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return BackupHealth{
			Status:       "error",
			BackupDir:    dir,
			SnapshotName: latest,
			DrillCommand: drillCmd,
			Message:      fmt.Sprintf("读取 manifest.json 失败: %v", err),
		}
	}
	var manifest struct {
		CreatedAt      string           `json:"created_at"`
		DataFilesCount int              `json:"data_files_count"`
		TableCounts    map[string]int64 `json:"table_counts"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return BackupHealth{
			Status:       "error",
			BackupDir:    dir,
			SnapshotName: latest,
			DrillCommand: drillCmd,
			Message:      fmt.Sprintf("解析 manifest.json 失败: %v", err),
		}
	}

	var createdPtr *time.Time
	ageHours := 0.0
	status := "ok"
	if t, tErr := time.Parse(time.RFC3339, manifest.CreatedAt); tErr == nil {
		utc := t.UTC()
		createdPtr = &utc
		ageHours = math.Round(time.Since(utc).Hours()*10) / 10
		if ageHours > 36 {
			status = "stale"
		}
	}
	return BackupHealth{
		Status:         status,
		BackupDir:      dir,
		SnapshotName:   latest,
		CreatedAt:      createdPtr,
		AgeHours:       ageHours,
		DataFilesCount: manifest.DataFilesCount,
		TableCounts:    manifest.TableCounts,
		DrillCommand:   fmt.Sprintf("./scripts/restore_all.sh --backup-dir '%s' --drill-only", filepath.Join(dir, latest)),
	}
}

func inspectGovernanceSummary(ctx context.Context, db *gorm.DB, tenantID uint64) GovernanceSummary {
	gs := GovernanceSummary{}
	if db == nil {
		return gs
	}
	if db.Migrator().HasTable("knowledges") {
		var failed int64
		q := db.WithContext(ctx).Table("knowledges").Where("deleted_at IS NULL AND parse_status = ?", "failed")
		if tenantID > 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		_ = q.Count(&failed).Error
		gs.FailedDocsCount = int(failed)

		var total int64
		qt := db.WithContext(ctx).Table("knowledges").Where("deleted_at IS NULL")
		if tenantID > 0 {
			qt = qt.Where("tenant_id = ?", tenantID)
		}
		_ = qt.Count(&total).Error
		gs.TotalDocsCount = int(total)

		var ocrImages int64
		hasTitle := db.Migrator().HasColumn("knowledges", "title")
		hasFileType := db.Migrator().HasColumn("knowledges", "file_type")
		if hasTitle || hasFileType {
			qi := db.WithContext(ctx).Table("knowledges").Where("deleted_at IS NULL")
			if tenantID > 0 {
				qi = qi.Where("tenant_id = ?", tenantID)
			}
			switch {
			case hasTitle && hasFileType:
				qi = qi.Where("(title LIKE ? OR LOWER(COALESCE(file_type, '')) IN ('png','jpg','jpeg','webp','image'))", "群聊图片-%")
			case hasTitle:
				qi = qi.Where("title LIKE ?", "群聊图片-%")
			default:
				qi = qi.Where("LOWER(COALESCE(file_type, '')) IN ('png','jpg','jpeg','webp','image')")
			}
			_ = qi.Count(&ocrImages).Error
		}
		gs.OCRImageDocsCount = int(ocrImages)
	}
	if db.Migrator().HasTable("eval_regression_schedules") {
		var active int64
		qa := db.WithContext(ctx).Table("eval_regression_schedules").Where("enabled = ?", true)
		if tenantID > 0 {
			qa = qa.Where("tenant_id = ?", tenantID)
		}
		_ = qa.Count(&active).Error
		gs.ActiveEvalSchedules = int(active)

		var reg int64
		qr := db.WithContext(ctx).Table("eval_regression_schedules").Where("last_status = ?", "regressed")
		if tenantID > 0 {
			qr = qr.Where("tenant_id = ?", tenantID)
		}
		_ = qr.Count(&reg).Error
		gs.RegressedEvalSchedules = int(reg)
	}
	if db.Migrator().HasTable("eval_benchmark_runs") {
		var lastRun struct {
			SuiteName string    `gorm:"column:suite_name"`
			PassRate  float64   `gorm:"column:pass_rate"`
			CreatedAt time.Time `gorm:"column:created_at"`
		}
		q := db.WithContext(ctx).Table("eval_benchmark_runs").Select("suite_name, pass_rate, created_at")
		if tenantID > 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		if err := q.Order("created_at DESC").Limit(1).Scan(&lastRun).Error; err == nil && lastRun.SuiteName != "" {
			gs.HasEvalRun = true
			gs.LatestEvalSuite = lastRun.SuiteName
			gs.LatestEvalPassRate = lastRun.PassRate
			t := lastRun.CreatedAt
			gs.LatestEvalAt = &t
		}
	}
	return gs
}
