package glossary

// Expander 是 chat pipeline 在检索前调用的可选 hook。
type Expander interface {
	Expand(query string, maxVariants int) []string
}

type defaultExpander struct{}

func (defaultExpander) Expand(q string, n int) []string { return Expand(q, n) }

// DefaultExpander 是基于 DefaultDictionary 的生产实现。
var DefaultExpander Expander = defaultExpander{}

var current Expander

// SetExpander 注册 Query 词条扩展器；nil 表示禁用（上游默认）。
func SetExpander(e Expander) { current = e }

// GetExpander 返回已注册的扩展器，或 nil。
func GetExpander() Expander { return current }

// ExpandDefault 是便捷函数：不经过全局 hook 直接使用词典。
// 
func ExpandDefault(q string, n int) []string { return DefaultExpander.Expand(q, n) }
