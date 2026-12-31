package bizsync

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/extension/openapi"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// Ingestor 定义低耦合入湖执行接口（生产环境由 *openapi.Handler 实现）。
type Ingestor interface {
	IngestStructuredItem(ctx context.Context, tenantID uint64, scope *types.TenantAPIKeyScope, req openapi.IngestStructuredRequest) openapi.IngestItemResult
}

// Service 编排通用 SQL / HTTP API 业务数据源的定时增量同步、测试预览与失败流水重放。
type Service struct {
	store        *Store
	ingestStore  *openapi.Store
	ingestor     Ingestor
	runningLocks sync.Map // connectorID -> struct{}

	// 仅用于同包单测注入 fake fetcher / client
	testHTTPClient *http.Client
	skipSSRFCheck  bool
	sqlFetcher     func(ctx context.Context, connectorType string, cfg ConnectorConfig, secret, cursor string, limit int) ([]map[string]any, error)
}

func NewService(store *Store, ingestStore *openapi.Store, ingestor Ingestor) *Service {
	return &Service{
		store:       store,
		ingestStore: ingestStore,
		ingestor:    ingestor,
		sqlFetcher:  FetchSQLRows,
	}
}

// SetIngestor 允许在容器装配完成后延迟注入开放网关入湖实现。
func (s *Service) SetIngestor(ing Ingestor) {
	s.ingestor = ing
}

// SetIngestStore 允许在容器装配完成后延迟注入入湖流水存储。
func (s *Service) SetIngestStore(st *openapi.Store) {
	s.ingestStore = st
}

// StartPollLoop 启动每分钟扫描一次的定时增量同步循环（由 container.go 注册 ResourceCleaner 优雅退出）。
func (s *Service) StartPollLoop(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.pollDueConnectors(ctx)
			}
		}
	}()
}

func (s *Service) pollDueConnectors(ctx context.Context) {
	if s == nil || s.store == nil || s.ingestor == nil {
		return
	}
	ok, release := s.store.TryAcquirePollLock(ctx)
	if !ok {
		return
	}
	defer release()

	connectors, err := s.store.ListConnectors(ctx, 0, true)
	if err != nil || len(connectors) == 0 {
		return
	}
	now := time.Now().UTC()
	for _, conn := range connectors {
		interval := conn.SyncIntervalMinutes
		if interval <= 0 {
			interval = DefaultIntervalMins
		}
		if conn.LastRunAt != nil && now.Sub(*conn.LastRunAt) < time.Duration(interval)*time.Minute {
			continue
		}
		tCtx := context.WithValue(ctx, types.TenantIDContextKey, conn.TenantID)
		tCtx = types.WithExecutionTenant(tCtx, conn.TenantID)
		func() {
			defer func() {
				if r := recover(); r != nil {
					logger.Errorf(ctx, "[InfoHub][BizSync] panic recovered connector=%s panic=%v", conn.ID, r)
					s.store.UpdateConnectorRunState(ctx, conn.TenantID, conn.ID, "failed", fmt.Sprintf("panic: %v", r), "")
				}
			}()
			if _, sErr := s.SyncConnector(tCtx, conn.TenantID, conn.ID, "connector_scheduled"); sErr != nil {
				logger.Warnf(ctx, "[InfoHub][BizSync] scheduled sync failed connector=%s err=%v", conn.ID, sErr)
			}
		}()
	}
}

// ValidateAndNormalizeInput 校验连接器基础字段、类型、只读 SQL/HTTP 参数与密级。
func ValidateAndNormalizeInput(in *ConnectorInput, isTest bool) (ConnectorConfig, error) {
	if in == nil {
		return ConnectorConfig{}, fmt.Errorf("请求体不能为空")
	}
	in.Name = strings.TrimSpace(in.Name)
	in.SourceSystem = strings.TrimSpace(in.SourceSystem)
	in.ConnectorType = strings.ToLower(strings.TrimSpace(in.ConnectorType))
	in.TargetKBID = strings.TrimSpace(in.TargetKBID)
	in.SensitivityLevel = strings.ToUpper(strings.TrimSpace(in.SensitivityLevel))

	if in.ConnectorType != ConnectorTypePostgres &&
		in.ConnectorType != ConnectorTypeMySQL &&
		in.ConnectorType != ConnectorTypeHTTPAPI {
		return ConnectorConfig{}, fmt.Errorf("connector_type 仅支持 sql_postgres、sql_mysql 或 http_api")
	}
	if !isTest {
		if in.Name == "" {
			return ConnectorConfig{}, fmt.Errorf("请填写连接器名称")
		}
		if in.TargetKBID == "" {
			return ConnectorConfig{}, fmt.Errorf("请选择目标知识库")
		}
		if in.SourceSystem == "" {
			in.SourceSystem = in.ConnectorType
		}
	}
	if in.SensitivityLevel == "" {
		in.SensitivityLevel = string(types.SensitivityInternal)
	}
	if _, valid := types.ParseSensitivityLevel(in.SensitivityLevel); !valid {
		return ConnectorConfig{}, fmt.Errorf("sensitivity_level 必须为 PUBLIC、INTERNAL、SENSITIVE 或 RESTRICTED")
	}
	if in.SyncIntervalMinutes <= 0 {
		in.SyncIntervalMinutes = DefaultIntervalMins
	}
	if in.SyncIntervalMinutes < 5 {
		in.SyncIntervalMinutes = 5
	}

	cfg := in.Config
	cfg.Normalize(in.ConnectorType)

	if in.ConnectorType == ConnectorTypeHTTPAPI {
		if strings.TrimSpace(cfg.EndpointURL) == "" {
			return ConnectorConfig{}, fmt.Errorf("HTTP API 连接器必须填写 endpoint_url")
		}
		method := strings.ToUpper(strings.TrimSpace(cfg.HTTPMethod))
		if method != http.MethodGet && method != http.MethodPost {
			return ConnectorConfig{}, fmt.Errorf("HTTP 方法仅支持 GET 或 POST")
		}
		cfg.HTTPMethod = method
	} else {
		if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.Database) == "" || strings.TrimSpace(cfg.Username) == "" {
			return ConnectorConfig{}, fmt.Errorf("SQL 连接器必须填写 host、database 与 username")
		}
		if err := ValidateReadOnlySQL(cfg.SQLQuery); err != nil {
			return ConnectorConfig{}, err
		}
	}
	return cfg, nil
}

// TestConnection 拉取最多 3 条样本并返回字段列表与模板渲染预览（不写入知识库）。
func (s *Service) TestConnection(ctx context.Context, tenantID uint64, in *ConnectorInput) (*TestResult, error) {
	cfg, err := ValidateAndNormalizeInput(in, true)
	if err != nil {
		return nil, err
	}
	secret := in.Secret
	if secret == "" && strings.TrimSpace(in.ID) != "" && s.store != nil {
		existing, gErr := s.store.GetConnector(ctx, tenantID, in.ID)
		if gErr == nil && existing != nil {
			plain, dErr := decryptSecret(existing.SecretEncrypted)
			if dErr != nil {
				return nil, fmt.Errorf("解密已存凭证失败: %w", dErr)
			}
			secret = plain
		}
	}

	rows, err := s.fetchRows(ctx, in.ConnectorType, cfg, secret, strings.TrimSpace(in.Cursor), 3)
	if err != nil {
		return nil, err
	}

	fieldSet := make(map[string]struct{})
	previews := make([]TestPreviewItem, 0, len(rows))
	for idx, row := range rows {
		for k := range row {
			fieldSet[k] = struct{}{}
		}
		extID, title, content, srcURL, cursorVal := renderRow(in.ID, cfg, row, idx)
		previews = append(previews, TestPreviewItem{
			ExternalID: extID,
			Title:      title,
			Content:    content,
			SourceURL:  srcURL,
			Cursor:     cursorVal,
		})
	}
	fields := make([]string, 0, len(fieldSet))
	for k := range fieldSet {
		fields = append(fields, k)
	}
	sort.Strings(fields)

	return &TestResult{
		SampleCount: len(previews),
		Fields:      fields,
		Previews:    previews,
	}, nil
}

// SyncConnector 执行一次连接器同步，记录批次统计与逐条入湖流水，并在成功时推进增量游标。
func (s *Service) SyncConnector(ctx context.Context, tenantID uint64, connectorID, triggerType string) (*SyncRun, error) {
	if s == nil || s.store == nil || s.ingestor == nil {
		return nil, fmt.Errorf("业务同步服务尚未初始化")
	}
	if _, loaded := s.runningLocks.LoadOrStore(connectorID, struct{}{}); loaded {
		return nil, fmt.Errorf("该连接器正在同步中，请稍后再试")
	}
	defer s.runningLocks.Delete(connectorID)

	start := time.Now()
	if triggerType == "" {
		triggerType = "connector_manual"
	}

	conn, err := s.store.GetConnector(ctx, tenantID, connectorID)
	if err != nil {
		return nil, err
	}
	run := &SyncRun{
		ID:            uuid.NewString(),
		TenantID:      tenantID,
		ConnectorID:   conn.ID,
		ConnectorName: conn.Name,
		SourceSystem:  conn.SourceSystem,
		TriggerType:   triggerType,
		CursorBefore:  conn.LastCursor,
		CursorAfter:   conn.LastCursor,
		StartedAt:     start.UTC(),
	}

	finish := func(status, errMsg, newCursor string) (*SyncRun, error) {
		now := time.Now().UTC()
		run.Status = status
		run.ErrorMessage = errMsg
		run.DurationMs = time.Since(start).Milliseconds()
		run.FinishedAt = &now
		if newCursor != "" {
			run.CursorAfter = newCursor
		}
		_ = s.store.CreateRun(ctx, run)
		s.store.UpdateConnectorRunState(ctx, tenantID, conn.ID, status, errMsg, newCursor)
		return run, nil
	}

	if err := s.store.ValidateKBOwnership(ctx, tenantID, conn.TargetKBID); err != nil {
		return finish("failed", err.Error(), "")
	}

	var cfg ConnectorConfig
	if err := json.Unmarshal([]byte(conn.ConfigJSON), &cfg); err != nil {
		return finish("failed", "解析连接器配置失败: "+err.Error(), "")
	}
	cfg.Normalize(conn.ConnectorType)

	secret, err := decryptSecret(conn.SecretEncrypted)
	if err != nil {
		return finish("failed", "解密连接器凭证失败: "+err.Error(), "")
	}

	rows, err := s.fetchRows(ctx, conn.ConnectorType, cfg, secret, conn.LastCursor, cfg.MaxRows)
	if err != nil {
		return finish("failed", err.Error(), "")
	}
	run.FetchedCount = len(rows)

	maxCursor := conn.LastCursor
	var firstErr string
	for idx, row := range rows {
		extID, title, content, srcURL, cursorVal := renderRow(conn.ID, cfg, row, idx)
		res := s.ingestor.IngestStructuredItem(ctx, tenantID, nil, openapi.IngestStructuredRequest{
			KBID:             conn.TargetKBID,
			ExternalID:       extID,
			SourceSystem:     conn.SourceSystem,
			SourceURL:        srcURL,
			ConnectorID:      conn.ID,
			TriggerType:      triggerType,
			Title:            title,
			Content:          content,
			Format:           "markdown",
			SensitivityLevel: conn.SensitivityLevel,
			OwnerDeptID:      conn.OwnerDeptID,
			Metadata: map[string]string{
				"connector_id":   conn.ID,
				"connector_name": conn.Name,
			},
		})
		switch res.Action {
		case "created":
			run.CreatedCount++
		case "updated":
			run.UpdatedCount++
		case "unchanged":
			run.UnchangedCnt++
		default:
			run.FailedCount++
			if firstErr == "" {
				firstErr = res.ErrorMessage
			}
		}
		if res.Success && cursorVal != "" && cursorVal > maxCursor {
			maxCursor = cursorVal
		}
	}

	status := "success"
	msg := fmt.Sprintf("拉取 %d 条：新增 %d、更新 %d、无变更 %d、失败 %d",
		run.FetchedCount, run.CreatedCount, run.UpdatedCount, run.UnchangedCnt, run.FailedCount)
	if run.FailedCount > 0 {
		if run.CreatedCount+run.UpdatedCount+run.UnchangedCnt > 0 {
			status = "partial"
		} else {
			status = "failed"
		}
		if firstErr != "" {
			msg += "；首个错误：" + firstErr
		}
	}

	advanceCursor := ""
	if maxCursor != "" && maxCursor != conn.LastCursor && (run.CreatedCount+run.UpdatedCount+run.UnchangedCnt > 0) {
		advanceCursor = maxCursor
	}
	return finish(status, msg, advanceCursor)
}

// ReplayIngestLog 基于失败流水保存的截断正文快照重新触发一次幂等入湖。
func (s *Service) ReplayIngestLog(ctx context.Context, tenantID uint64, logID string) (*openapi.IngestItemResult, error) {
	if s == nil || s.ingestStore == nil || s.ingestor == nil {
		return nil, fmt.Errorf("入湖重放服务尚未初始化")
	}
	entry, err := s.ingestStore.GetIngestLogByID(ctx, tenantID, logID)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return nil, fmt.Errorf("未找到对应的接入流水记录")
	}
	if strings.TrimSpace(entry.ContentSnapshot) == "" {
		return nil, fmt.Errorf("该条流水未保留可重放正文快照（可能为文件流上传或空正文错误）")
	}
	meta := map[string]string{}
	if entry.MetadataJSON != "" {
		_ = json.Unmarshal([]byte(entry.MetadataJSON), &meta)
	}
	res := s.ingestor.IngestStructuredItem(ctx, tenantID, nil, openapi.IngestStructuredRequest{
		KBID:             entry.KBID,
		ExternalID:       entry.ExternalID,
		SourceSystem:     entry.SourceSystem,
		SourceURL:        entry.SourceURL,
		ConnectorID:      entry.ConnectorID,
		TriggerType:      "replay",
		Title:            entry.Title,
		Content:          entry.ContentSnapshot,
		Format:           entry.Format,
		SensitivityLevel: entry.SensitivityLevel,
		OwnerDeptID:      entry.OwnerDeptID,
		Metadata:         meta,
	})
	return &res, nil
}

func (s *Service) fetchRows(
	ctx context.Context,
	connectorType string,
	cfg ConnectorConfig,
	secret, cursor string,
	limit int,
) ([]map[string]any, error) {
	if connectorType == ConnectorTypeHTTPAPI {
		return FetchHTTPRows(ctx, cfg, secret, cursor, limit, s.testHTTPClient, s.skipSSRFCheck)
	}
	if s.sqlFetcher != nil {
		return s.sqlFetcher(ctx, connectorType, cfg, secret, cursor, limit)
	}
	return FetchSQLRows(ctx, connectorType, cfg, secret, cursor, limit)
}

func renderRow(connectorID string, cfg ConnectorConfig, row map[string]any, idx int) (extID, title, content, srcURL, cursorVal string) {
	if f := strings.TrimSpace(cfg.ExternalIDField); f != "" {
		if v, ok := lookupPath(row, f); ok && v != nil {
			extID = strings.TrimSpace(formatValue(v))
		}
	}
	if extID == "" {
		for _, candidate := range []string{"id", "external_id", "code", "doc_no", "bill_no"} {
			if v, ok := row[candidate]; ok && v != nil && strings.TrimSpace(formatValue(v)) != "" {
				extID = fmt.Sprintf("%s-%s", connectorID, strings.TrimSpace(formatValue(v)))
				break
			}
		}
	}
	if extID == "" {
		extID = fmt.Sprintf("%s-row-%d", connectorID, idx+1)
	}

	title = strings.TrimSpace(RenderTemplate(cfg.TitleTemplate, row))
	if title == "" {
		for _, candidate := range []string{"title", "name", "subject", "bill_no", "code", "id"} {
			if v, ok := row[candidate]; ok && v != nil && strings.TrimSpace(formatValue(v)) != "" {
				title = strings.TrimSpace(formatValue(v))
				break
			}
		}
	}
	if title == "" {
		title = extID
	}

	content = strings.TrimSpace(RenderTemplate(cfg.ContentTemplate, row))
	if content == "" {
		content = RenderDefaultMarkdown(title, row)
	}

	srcURL = strings.TrimSpace(RenderTemplate(cfg.SourceURLTemplate, row))
	if f := strings.TrimSpace(cfg.CursorField); f != "" {
		if v, ok := lookupPath(row, f); ok && v != nil {
			cursorVal = strings.TrimSpace(formatValue(v))
		}
	}
	return extID, title, content, srcURL, cursorVal
}
