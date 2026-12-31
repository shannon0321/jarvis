package eval

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// InboxPayload is what an InboxReceived rule matches of the item its invocation holds (assistantwire.InboxEvent).
type InboxPayload struct {
	Tier         string `json:"tier"`
	minute       int
	Source       string `json:"source"`
	AdapterID    string `json:"adapter_id"`
	ChannelKind  string `json:"channel_kind"`
	Conversation struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"conversation"`
	Sender      string `json:"sender"`
	AddressedTo string `json:"addressed_to"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Text        string `json:"text"`
}

type matchPayload struct {
	InboxPayload
	ChannelID  string   `json:"channel_id"`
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
	// An exchange between Agents (hookwire.A2APayload), whose words are Text.
	PeerKind  string   `json:"peer_kind"`
	PeerID    string   `json:"peer_id"`
	Intent    string   `json:"intent"`
	OtherText []string `json:"other_text"`
}

type predicate func(hookwire.SessionContext, matchPayload) bool

// compileMatcher is m as it matches, nil when m says nothing and so matches everything.
func compileMatcher(m hookwire.Matcher) (predicate, error) {
	if m.Roles == nil && m.Harnesses == nil && m.ToolKinds == nil && m.ToolNames == nil && m.SignalKinds == nil &&
		m.CommandRegex == "" && m.CwdGlobs == nil && m.PathGlobs == nil && m.Any == nil && inboxKey(m) == "" && a2aKey(m) == "" {
		return nil, nil
	}
	return compilePredicate(m)
}

func decodePayload(raw json.RawMessage) matchPayload {
	var p matchPayload
	_ = json.Unmarshal(raw, &p)
	return p
}

// compileExpr compiles a match regex, nil when there is none.
func compileExpr(key, expr string) (*regexp.Regexp, error) {
	if expr == "" {
		return nil, nil
	}
	r, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid %s", key)
	}
	return r, nil
}

// An owner's wall-clock range is half open. An end before the start crosses midnight.
type timeWindow struct{ start, end int }

func (w timeWindow) includes(minute int) bool {
	if w.start < w.end {
		return minute >= w.start && minute < w.end
	}
	return minute >= w.start || minute < w.end
}

func clockMinute(t time.Time) int { return t.Hour()*60 + t.Minute() }

func compileWindows(values []string) ([]timeWindow, error) {
	var windows []timeWindow
	for _, raw := range values {
		start, end, _ := strings.Cut(raw, "-")
		a, errA := time.Parse("15:04", start)
		b, errB := time.Parse("15:04", end)
		if errA != nil || errB != nil || len(raw) != 11 || a.Equal(b) {
			return nil, fmt.Errorf("match.time_windows takes HH:MM-HH:MM with distinct endpoints")
		}
		windows = append(windows, timeWindow{clockMinute(a), clockMinute(b)})
	}
	return windows, nil
}

func inside(windows []timeWindow, minute int) bool {
	return len(windows) == 0 || slices.ContainsFunc(windows, func(w timeWindow) bool { return w.includes(minute) })
}

func compilePredicate(m hookwire.Matcher) (predicate, error) {
	for _, tier := range m.Tiers {
		if !inboxTier(tier) {
			return nil, fmt.Errorf("match.tiers takes action, fyi or noise")
		}
	}
	windows, err := compileWindows(m.TimeWindows)
	if err != nil {
		return nil, err
	}
	command, err := compileExpr("command_regex", m.CommandRegex)
	if err != nil {
		return nil, err
	}
	title, err := compileExpr("title_regex", m.TitleRegex)
	if err != nil {
		return nil, err
	}
	text, err := compileExpr("text_regex", m.TextRegex)
	if err != nil {
		return nil, err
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
		if !listed(m.Tiers, p.Tier) || !inside(windows, p.minute) ||
			!listed(m.Sources, p.Source) || !listed(m.AdapterIds, p.AdapterID) || !listed(m.ChannelKinds, p.ChannelKind) ||
			!(listed(m.Conversations, p.Conversation.ID) || listed(m.Conversations, p.Conversation.Name)) ||
			!listed(m.Senders, p.Sender) || !listed(m.AddressedTo, p.AddressedTo) || !listed(m.Kinds, p.Kind) ||
			!listed(m.ChannelIds, p.ChannelID) ||
			title != nil && !title.MatchString(p.Title) ||
			text != nil && !text.MatchString(p.Text) && !slices.ContainsFunc(p.OtherText, text.MatchString) {
			return false
		}
		if !listed(m.PeerKinds, p.PeerKind) || !peerListed(m.PeerIds, p) || !listed(m.Intents, p.Intent) {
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

// peerListed: a registered Agent goes by its id and by peer:<id>, as a2a_sessions lists it.
func peerListed(list []string, p matchPayload) bool {
	return listed(list, p.PeerID) || p.PeerKind == hookwire.PeerExternal && slices.Contains(list, a2awire.PeerPrefix+p.PeerID)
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
