package im

import (
	"sort"
	"strings"
)

// CommandRegistry maps slash-command names to their handlers.
type CommandRegistry struct {
	commands map[string]Command
}

// NewCommandRegistry returns an empty registry.
func NewCommandRegistry() *CommandRegistry {
	return &CommandRegistry{commands: make(map[string]Command)}
}

// Register adds cmd to the registry under its Name(). Panics on duplicate names
// to surface misconfiguration at startup rather than silently ignoring it.
func (r *CommandRegistry) Register(cmd Command) {
	key := strings.ToLower(cmd.Name())
	if _, exists := r.commands[key]; exists {
		panic("im: duplicate command registration: " + key)
	}
	r.commands[key] = cmd
}

// Parse checks whether content is a slash-command and, if so, returns the
// matching Command and the remaining tokens as args.
//
// It returns (nil, nil, false) when:
//   - content does not start with "/"
//   - the first token after "/" has no registered handler
//
// Note: unrecognised slash-words are deliberately NOT matched here so that
// the caller can decide whether to treat them as unknown commands (show help)
// or pass them through to the QA pipeline (e.g. "/api/v2/users" paths).
// Use LooksLikeCommand to distinguish the two cases.
func (r *CommandRegistry) Parse(content string) (Command, []string, bool) {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "/") {
		return nil, nil, false
	}
	parts := strings.Fields(content[1:])
	if len(parts) == 0 {
		return nil, nil, false
	}
	name := strings.ToLower(parts[0])
	cmd, ok := r.commands[name]
	if !ok {
		return nil, nil, false
	}
	return cmd, parts[1:], true
}

// NaturalCommand is a Command that can also be invoked by a Chinese phrase
// without the leading slash (e.g. "总结群聊" after WeCom strips "@小邦").
type NaturalCommand interface {
	Command
	NaturalNames() []string
}

// ParseNatural matches natural-language command aliases. Longer aliases win so
// "总结群聊历史" can never be shadowed by "总结群聊".
func (r *CommandRegistry) ParseNatural(content string) (Command, []string, bool) {
	content = strings.TrimSpace(content)
	type candidate struct {
		cmd   Command
		name  string
		score int
	}
	candidates := make([]candidate, 0)
	for _, cmd := range r.commands {
		nc, ok := cmd.(NaturalCommand)
		if !ok {
			continue
		}
		for _, raw := range nc.NaturalNames() {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			candidates = append(candidates, candidate{cmd: cmd, name: name, score: len([]rune(name))})
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	for _, c := range candidates {
		if content == c.name {
			return c.cmd, nil, true
		}
		if strings.HasPrefix(content, c.name+" ") || strings.HasPrefix(content, c.name+"\t") {
			args := strings.Fields(strings.TrimSpace(content[len(c.name):]))
			return c.cmd, args, true
		}
	}
	return nil, nil, false
}

// IsRegistered returns true when content starts with a registered command name.
// It is cheaper than Parse because it does not allocate a result.
func (r *CommandRegistry) IsRegistered(content string) bool {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "/") {
		return false
	}
	parts := strings.Fields(content[1:])
	if len(parts) == 0 {
		return false
	}
	_, ok := r.commands[strings.ToLower(parts[0])]
	return ok
}

// All returns every registered command.
func (r *CommandRegistry) All() []Command {
	cmds := make([]Command, 0, len(r.commands))
	for _, cmd := range r.commands {
		cmds = append(cmds, cmd)
	}
	return cmds
}

// LooksLikeCommand returns true when content appears to be a command attempt—
// it starts with "/" and the first token contains no further "/" separators.
//
// This distinguishes "/help" (command attempt) from "/api/v2/users" (URL path
// that should fall through to the QA pipeline).
func LooksLikeCommand(content string) bool {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "/") {
		return false
	}
	parts := strings.Fields(content[1:])
	if len(parts) == 0 {
		return false
	}
	return !strings.Contains(parts[0], "/")
}
