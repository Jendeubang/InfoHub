package glossary

// Expander is the optional hook consumed by the chat pipeline before retrieval.
type Expander interface {
	Expand(query string, maxVariants int) []string
}

type defaultExpander struct{}

func (defaultExpander) Expand(q string, n int) []string { return Expand(q, n) }

// DefaultExpander is the production implementation backed by DefaultDictionary.
var DefaultExpander Expander = defaultExpander{}

var current Expander

// SetExpander registers the query-term expander. nil disables (upstream default).
func SetExpander(e Expander) { current = e }

// GetExpander returns the registered expander, or nil.
func GetExpander() Expander { return current }

// ExpandDefault is a convenience for callers that want the dictionary without
// going through the global hook.
func ExpandDefault(q string, n int) []string { return DefaultExpander.Expand(q, n) }
