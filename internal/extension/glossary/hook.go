package glossary

import "context"

// Expander 是 chat pipeline 在检索前调用的可选 hook。
type Expander interface {
	Expand(query string, maxVariants int) []string
}

// ContextExpander 在基础 Expander 上增加租户上下文感知与全渠道 BM25 关键词扩展能力。
type ContextExpander interface {
	Expander
	ExpandContext(ctx context.Context, query string, maxVariants int) []string
	BoostKeywordsContext(ctx context.Context, query string) string
}

type defaultExpander struct{}

func (defaultExpander) Expand(q string, n int) []string { return Expand(q, n) }

// DefaultExpander 是基于 DefaultDictionary 的生产实现。
var DefaultExpander Expander = defaultExpander{}

var (
	current        Expander
	currentContext ContextExpander
)

// SetExpander 注册 Query 词条扩展器；nil 表示禁用（上游默认）。
func SetExpander(e Expander) { current = e }

// GetExpander 返回已注册的扩展器，或 nil。
func GetExpander() Expander { return current }

// SetContextExpander 注册支持租户词典上下文的扩展器，同时同步设置基础 Expander。
func SetContextExpander(e ContextExpander) {
	currentContext = e
	if e != nil {
		current = e
	}
}

// GetContextExpander 返回支持租户上下文的扩展器，或 nil。
func GetContextExpander() ContextExpander { return currentContext }

// BoostKeywords 在任意检索入口（Web、OpenAPI /retrieve、WorkBuddy MCP）为 BM25 查询补充同义词。
// 若未注册 ContextExpander，则回退使用 DefaultDictionary 做零开销本地扩展。
func BoostKeywords(ctx context.Context, query string) string {
	if currentContext != nil {
		return currentContext.BoostKeywordsContext(ctx, query)
	}
	extra := ExtractSynonymTokens(query, DefaultDictionary, 8)
	if len(extra) == 0 {
		return query
	}
	return joinQueryTokens(query, extra)
}

// ExpandDefault 是便捷函数：不经过全局 hook 直接使用词典。
func ExpandDefault(q string, n int) []string { return DefaultExpander.Expand(q, n) }
