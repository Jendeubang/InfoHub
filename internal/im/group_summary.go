package im

import "context"

// GroupSummarizer produces a Markdown summary for the current IM group chat.
//
// The implementation lives in an extension package (ADR-006). It is stored as
// a global hook because commands are constructed once at service startup and
// have no direct access to the container.
type GroupSummarizer interface {
	Summarize(ctx context.Context, chatID, sender string, hours int) (string, error)
}

var currentGroupSummarizer GroupSummarizer

// SetGroupSummarizer registers the extension-backed group summarizer.
func SetGroupSummarizer(s GroupSummarizer) {
	currentGroupSummarizer = s
}

// GetGroupSummarizer returns the registered summarizer (may be nil).
func GetGroupSummarizer() GroupSummarizer {
	return currentGroupSummarizer
}
