package eval

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

type matchPayload struct {
	ToolName   string   `json:"tool_name"`
	RawName    string   `json:"raw_tool_name"`
	ToolKind   string   `json:"tool_kind"`
	SignalKind string   `json:"signal_kind"`
	Command    string   `json:"command"`
	Path       string   `json:"path"`
	Paths      []string `json:"paths"`
	ToolInput  struct {
		Command  string   `json:"command"`
		Path     string   `json:"path"`
		FilePath string   `json:"file_path"`
		Paths    []string `json:"paths"`
	} `json:"tool_input"`
}

type predicate func(hookwire.SessionContext, matchPayload) bool

// compileMatcher is m as it matches, nil when m says nothing and so matches everything.
func compileMatcher(m hookwire.Matcher) (predicate, error) {
	if m.Roles == nil && m.Harnesses == nil && m.ToolKinds == nil && m.ToolNames == nil && m.SignalKinds == nil &&
		m.CommandRegex == "" && m.CwdGlobs == nil && m.PathGlobs == nil && m.Any == nil {
		return nil, nil
	}
	return compilePredicate(m)
}

func decodePayload(raw json.RawMessage) matchPayload {
	var p matchPayload
	_ = json.Unmarshal(raw, &p)
	return p
}

func compilePredicate(m hookwire.Matcher) (predicate, error) {
	var command *regexp.Regexp
	var err error
	if m.CommandRegex != "" {
		command, err = regexp.Compile(m.CommandRegex)
		if err != nil {
			return nil, fmt.Errorf("invalid command_regex")
		}
	}
	cwd, err := compileGlobs(m.CwdGlobs)
	if err != nil {
		return nil, err
	}
	path, err := compileGlobs(m.PathGlobs)
	if err != nil {
		return nil, err
	}
	any := make([]predicate, 0, len(m.Any))
	for _, branch := range m.Any {
		pred, err := compilePredicate(branch)
		if err != nil {
			return nil, err
		}
		any = append(any, pred)
	}
	return func(s hookwire.SessionContext, p matchPayload) bool {
		if !listed(m.Roles, s.Role) || !listed(m.Harnesses, s.Harness) || !listed(m.ToolKinds, p.ToolKind) ||
			!(listed(m.ToolNames, p.ToolName) || listed(m.ToolNames, p.RawName)) || !listed(m.SignalKinds, p.SignalKind) ||
			(command != nil && (p.Command == "" || !command.MatchString(p.Command)) && (p.ToolInput.Command == "" || !command.MatchString(p.ToolInput.Command))) ||
			(len(cwd) != 0 && !matchesGlob(cwd, s.Cwd)) {
			return false
		}
		if len(path) != 0 && !matchesGlob(path, p.Path, p.ToolInput.Path, p.ToolInput.FilePath) &&
			!matchesGlob(path, p.Paths...) && !matchesGlob(path, p.ToolInput.Paths...) {
			return false
		}
		return len(any) == 0 || slices.ContainsFunc(any, func(pred predicate) bool { return pred(s, p) })
	}, nil
}

func listed(list []string, value string) bool {
	return len(list) == 0 || slices.Contains(list, value)
}

func compileGlobs(globs []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(globs))
	for _, glob := range globs {
		var expr strings.Builder
		expr.WriteByte('^')
		for i := 0; i < len(glob); i++ {
			switch glob[i] {
			case '*':
				if strings.HasPrefix(glob[i:], "**/") {
					expr.WriteString("(?:.*/)?")
					i += 2
				} else if strings.HasPrefix(glob[i:], "**") {
					expr.WriteString(".*")
					i++
				} else {
					expr.WriteString("[^/]*")
				}
			case '?':
				expr.WriteString("[^/]")
			case '[':
				end := strings.IndexByte(glob[i:], ']')
				if end < 2 {
					return nil, fmt.Errorf("invalid glob character class")
				}
				expr.WriteString(glob[i : i+end+1])
				i += end
			default:
				expr.WriteString(regexp.QuoteMeta(glob[i : i+1]))
			}
		}
		expr.WriteByte('$')
		r, err := regexp.Compile(expr.String())
		if err != nil {
			return nil, fmt.Errorf("invalid glob")
		}
		out = append(out, r)
	}
	return out, nil
}

func matchesGlob(globs []*regexp.Regexp, values ...string) bool {
	for _, v := range values {
		v = strings.ReplaceAll(v, "\\", "/")
		if v != "" && slices.ContainsFunc(globs, func(r *regexp.Regexp) bool { return r.MatchString(v) }) {
			return true
		}
	}
	return false
}
