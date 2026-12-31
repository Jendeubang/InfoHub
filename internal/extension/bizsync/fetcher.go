package bizsync

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/Tencent/WeKnora/internal/utils"
)

const (
	fetchTimeout     = 15 * time.Second
	maxHTTPBodyBytes = 10 * 1024 * 1024
)

// FetchSQLRows 通过 SSRF 安全拨号器连接只读 PostgreSQL / MySQL 并拉取最多 limit 行结果。
func FetchSQLRows(
	ctx context.Context,
	connectorType string,
	cfg ConnectorConfig,
	secret string,
	cursor string,
	limit int,
) ([]map[string]any, error) {
	if err := ValidateReadOnlySQL(cfg.SQLQuery); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(cfg.Host)
	dbName := strings.TrimSpace(cfg.Database)
	user := strings.TrimSpace(cfg.Username)
	if host == "" || dbName == "" || user == "" {
		return nil, fmt.Errorf("SQL 连接器必须填写 host、database 与 username")
	}
	if limit <= 0 || limit > HardMaxRows {
		limit = DefaultMaxRows
	}
	cfg.Normalize(connectorType)

	db, err := openSSRFSafeSQLDB(connectorType, cfg, secret)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	qCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	return queryRowsWithDB(qCtx, db, connectorType, cfg.SQLQuery, cursor, limit)
}

func openSSRFSafeSQLDB(connectorType string, cfg ConnectorConfig, secret string) (*sql.DB, error) {
	addr := fmt.Sprintf("%s:%d", strings.TrimSpace(cfg.Host), cfg.Port)
	switch connectorType {
	case ConnectorTypeMySQL:
		utils.RegisterMySQLSSRFDialer()
		mcfg := mysql.NewConfig()
		mcfg.User = strings.TrimSpace(cfg.Username)
		mcfg.Passwd = secret
		mcfg.Net = utils.MySQLSSRFNetwork
		mcfg.Addr = addr
		mcfg.DBName = strings.TrimSpace(cfg.Database)
		mcfg.ParseTime = true
		mcfg.Timeout = fetchTimeout
		mcfg.ReadTimeout = fetchTimeout
		mcfg.WriteTimeout = fetchTimeout
		mcfg.Params = map[string]string{
			"charset": "utf8mb4",
		}
		return sql.Open("mysql", mcfg.FormatDSN())

	case ConnectorTypePostgres:
		sslMode := strings.TrimSpace(cfg.SSLMode)
		if sslMode == "" {
			sslMode = "prefer"
		}
		dsnURL := &url.URL{
			Scheme: "postgres",
			User:   url.UserPassword(strings.TrimSpace(cfg.Username), secret),
			Host:   addr,
			Path:   "/" + strings.TrimPrefix(strings.TrimSpace(cfg.Database), "/"),
		}
		q := dsnURL.Query()
		q.Set("sslmode", sslMode)
		q.Set("default_transaction_read_only", "on")
		q.Set("statement_timeout", "15000")
		dsnURL.RawQuery = q.Encode()
		pgCfg, err := pgx.ParseConfig(dsnURL.String())
		if err != nil {
			return nil, fmt.Errorf("解析 PostgreSQL 连接参数失败: %w", err)
		}
		pgCfg.ConnectTimeout = fetchTimeout
		pgCfg.DialFunc = func(dialCtx context.Context, network, dialAddr string) (net.Conn, error) {
			return utils.SSRFSafeDialContext(dialCtx, network, dialAddr)
		}
		return stdlib.OpenDB(*pgCfg), nil

	default:
		return nil, fmt.Errorf("不支持的 SQL 连接器类型: %s", connectorType)
	}
}

// queryRowsWithDB 执行参数化只读查询并扫描动态列（便于单测通过 go-sqlmock 直接验证）。
func queryRowsWithDB(
	ctx context.Context,
	db *sql.DB,
	connectorType string,
	rawSQL string,
	cursor string,
	limit int,
) ([]map[string]any, error) {
	if err := ValidateReadOnlySQL(rawSQL); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > HardMaxRows {
		limit = DefaultMaxRows
	}
	query, args := PrepareParameterizedSQL(rawSQL, connectorType, cursor)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("执行只读查询失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("读取查询列名失败: %w", err)
	}

	out := make([]map[string]any, 0)
	for rows.Next() && len(out) < limit {
		rawVals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range rawVals {
			ptrs[i] = &rawVals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("读取查询行失败: %w", err)
		}
		item := make(map[string]any, len(cols))
		for i, col := range cols {
			switch v := rawVals[i].(type) {
			case []byte:
				item[col] = string(v)
			case time.Time:
				item[col] = v.UTC().Format(time.RFC3339)
			default:
				item[col] = v
			}
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历查询结果失败: %w", err)
	}
	return out, nil
}

// FetchHTTPRows 通过 SSRF 安全 HTTP 客户端拉取业务 REST API JSON 数组。
func FetchHTTPRows(
	ctx context.Context,
	cfg ConnectorConfig,
	secret string,
	cursor string,
	limit int,
	overrideClient *http.Client,
	skipSSRFCheck bool,
) ([]map[string]any, error) {
	endpoint := strings.TrimSpace(cfg.EndpointURL)
	if endpoint == "" {
		return nil, fmt.Errorf("HTTP API 连接器必须填写 endpoint_url")
	}
	if !skipSSRFCheck {
		if err := utils.ValidateURLForSSRF(endpoint); err != nil {
			return nil, fmt.Errorf("接口地址被安全策略拦截: %w", err)
		}
	}
	cfg.Normalize(ConnectorTypeHTTPAPI)
	if limit <= 0 || limit > HardMaxRows {
		limit = DefaultMaxRows
	}

	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("非法 endpoint_url: %w", err)
	}
	if cfg.CursorParam != "" && cursor != "" && (cfg.CursorInQuery || strings.EqualFold(cfg.HTTPMethod, http.MethodGet)) {
		q := parsed.Query()
		q.Set(strings.TrimSpace(cfg.CursorParam), cursor)
		parsed.RawQuery = q.Encode()
	}

	method := strings.ToUpper(strings.TrimSpace(cfg.HTTPMethod))
	if method != http.MethodGet && method != http.MethodPost {
		return nil, fmt.Errorf("仅支持 GET 或 POST 方法")
	}

	var bodyReader io.Reader
	if method == http.MethodPost && strings.TrimSpace(cfg.RequestBody) != "" {
		renderedBody := cursorPlaceholderRe.ReplaceAllString(cfg.RequestBody, cursor)
		bodyReader = bytes.NewBufferString(renderedBody)
	}

	reqCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, parsed.String(), bodyReader)
	if err != nil {
		return nil, fmt.Errorf("构造 HTTP 请求失败: %w", err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(strings.TrimSpace(k), v)
		}
	}

	switch strings.ToLower(strings.TrimSpace(cfg.AuthType)) {
	case AuthTypeBearer:
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
	case AuthTypeAPIKeyHeader:
		hdr := strings.TrimSpace(cfg.AuthHeader)
		if hdr == "" {
			hdr = "X-API-Key"
		}
		if secret != "" {
			req.Header.Set(hdr, secret)
		}
	case AuthTypeBasic:
		if cfg.Username != "" || secret != "" {
			req.SetBasicAuth(cfg.Username, secret)
		}
	}

	client := overrideClient
	if client == nil {
		client = utils.NewSSRFSafeHTTPClient(utils.SSRFSafeHTTPClientConfig{
			Timeout:                 fetchTimeout,
			MaxRedirects:            3,
			SameOriginRedirectsOnly: true,
		})
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求业务接口失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("业务接口返回异常状态 %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取接口响应失败: %w", err)
	}
	if len(bodyBytes) > maxHTTPBodyBytes {
		return nil, fmt.Errorf("接口响应体积超过 10MB 上限")
	}

	items, err := ExtractJSONItems(bodyBytes, cfg.ItemsPath)
	if err != nil {
		return nil, err
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}
