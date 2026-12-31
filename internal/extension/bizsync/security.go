package bizsync

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	forbiddenSQLKeywordRe = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|DROP|ALTER|TRUNCATE|CREATE|GRANT|REVOKE|EXEC|EXECUTE|CALL|COPY|OUTFILE|DUMPFILE|LOAD_FILE|PG_READ_FILE|PG_LS_DIR|SET|PRAGMA|ATTACH|DETACH|MERGE|REPLACE)\b`)
	templateVarRe         = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)
	cursorPlaceholderRe   = regexp.MustCompile(`\{\{\s*cursor\s*\}\}`)
)

// ValidateReadOnlySQL 严格校验连接器 SQL 仅允许单条只读 SELECT / WITH 查询。
func ValidateReadOnlySQL(rawSQL string) error {
	trimmed := strings.TrimSpace(rawSQL)
	if trimmed == "" {
		return fmt.Errorf("SQL 查询语句不能为空")
	}
	// 允许末尾单个分号，剥离后禁止出现任何分号或注释符（防止多语句与注释绕过）。
	trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, ";"))
	stripped := stripSingleQuotedLiterals(trimmed)

	if strings.Contains(stripped, ";") {
		return fmt.Errorf("仅允许单条只读 SELECT/WITH 查询，禁止多语句分号")
	}
	if strings.Contains(stripped, "--") || strings.Contains(stripped, "/*") || strings.Contains(stripped, "*/") {
		return fmt.Errorf("SQL 查询不允许包含注释符（-- 或 /* */）")
	}

	upper := strings.ToUpper(strings.TrimSpace(stripped))
	if !strings.HasPrefix(upper, "SELECT ") && !strings.HasPrefix(upper, "SELECT\n") && !strings.HasPrefix(upper, "SELECT\t") &&
		!strings.HasPrefix(upper, "WITH ") && !strings.HasPrefix(upper, "WITH\n") && !strings.HasPrefix(upper, "WITH\t") {
		return fmt.Errorf("仅允许以 SELECT 或 WITH 开头的只读查询")
	}

	if kw := forbiddenSQLKeywordRe.FindString(stripped); kw != "" {
		return fmt.Errorf("检测到禁止的 SQL 关键字: %s", strings.ToUpper(kw))
	}
	return nil
}

// stripSingleQuotedLiterals 将单引号字符串字面量替换为占位空格，避免关键词误判与注释绕过误漏。
func stripSingleQuotedLiterals(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSingle := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !inSingle {
			if ch == '\'' {
				inSingle = true
				b.WriteString("''")
			} else {
				b.WriteByte(ch)
			}
			continue
		}
		if ch == '\'' {
			if i+1 < len(s) && s[i+1] == '\'' {
				i++ // SQL 转义引号 ''
				continue
			}
			inSingle = false
		}
	}
	return b.String()
}

// PrepareParameterizedSQL 将 {{cursor}} 占位符安全转换为参数化占位符（Postgres 使用 $1，MySQL 使用 ?）。
func PrepareParameterizedSQL(rawSQL, connectorType, cursor string) (string, []any) {
	cleaned := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rawSQL), ";"))
	if !cursorPlaceholderRe.MatchString(cleaned) {
		return cleaned, nil
	}
	placeholder := "?"
	if connectorType == ConnectorTypePostgres {
		placeholder = "$1"
	}
	idx := 0
	args := make([]any, 0, 1)
	query := cursorPlaceholderRe.ReplaceAllStringFunc(cleaned, func(_ string) string {
		if idx == 0 {
			args = append(args, cursor)
			idx++
			return placeholder
		}
		if connectorType == ConnectorTypePostgres {
			return "$1"
		}
		args = append(args, cursor)
		idx++
		return "?"
	})
	return query, args
}

// RenderTemplate 用 {{field}} 或 {{nested.field}} 渲染行数据模板。
func RenderTemplate(tmpl string, row map[string]any) string {
	if strings.TrimSpace(tmpl) == "" {
		return ""
	}
	return templateVarRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		sub := templateVarRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return ""
		}
		val, ok := lookupPath(row, sub[1])
		if !ok || val == nil {
			return ""
		}
		return formatValue(val)
	})
}

// RenderDefaultMarkdown 将任意业务行对象按排序键渲染为结构化 Markdown 文档表格。
func RenderDefaultMarkdown(title string, row map[string]any) string {
	keys := make([]string, 0, len(row))
	for k := range row {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	if strings.TrimSpace(title) != "" {
		b.WriteString("# ")
		b.WriteString(strings.TrimSpace(title))
		b.WriteString("\n\n")
	}
	b.WriteString("| 字段 | 值 |\n| :--- | :--- |\n")
	for _, k := range keys {
		val := strings.ReplaceAll(formatValue(row[k]), "\n", " ")
		val = strings.ReplaceAll(val, "|", "\\|")
		b.WriteString("| ")
		b.WriteString(k)
		b.WriteString(" | ")
		b.WriteString(val)
		b.WriteString(" |\n")
	}
	return b.String()
}

// ExtractJSONItems 根据点分隔路径（如 data.items）从 HTTP JSON 响应体中提取记录数组。
func ExtractJSONItems(body []byte, itemsPath string) ([]map[string]any, error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("解析 JSON 响应失败: %w", err)
	}
	target := root
	path := strings.TrimSpace(itemsPath)
	if path != "" {
		for _, seg := range strings.Split(path, ".") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			m, ok := target.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("items_path=%q 路径节点 %q 不是对象", path, seg)
			}
			next, exists := m[seg]
			if !exists {
				return nil, fmt.Errorf("items_path=%q 路径节点 %q 不存在", path, seg)
			}
			target = next
		}
	}

	slice, ok := target.([]any)
	if !ok {
		if obj, isObj := target.(map[string]any); isObj {
			return []map[string]any{obj}, nil
		}
		return nil, fmt.Errorf("响应目标节点不是数组（items_path=%q）", path)
	}

	out := make([]map[string]any, 0, len(slice))
	for _, el := range slice {
		if m, ok := el.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func lookupPath(row map[string]any, path string) (any, bool) {
	if row == nil || path == "" {
		return nil, false
	}
	if v, ok := row[path]; ok {
		return v, true
	}
	parts := strings.Split(path, ".")
	var cur any = row
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[part]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func formatValue(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return val
	case []byte:
		return string(val)
	case map[string]any, []any:
		raw, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprint(val)
		}
		return string(raw)
	default:
		return fmt.Sprint(val)
	}
}
