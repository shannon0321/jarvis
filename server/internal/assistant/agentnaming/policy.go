// Package agentnaming classifies and projects native session titles.
package agentnaming

import (
	"cmp"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const TitleRunes = 40

// A distinct manager-owned ledger preserves manual intent, dispatched initial titles, and supervisor titles across
// restarts. Historical automatic-naming fields remain on the struct for backwards-compatible JSON reads.
type Record struct {
	Machine         string    `json:"machine"`
	Session         string    `json:"session"`
	Title           string    `json:"title,omitempty"`
	RawTitle        string    `json:"raw_title,omitempty"`
	Manual          bool      `json:"manual,omitempty"`
	InitialTitle    string    `json:"initial_title,omitempty"`
	DerivedTitle    string    `json:"derived_title,omitempty"` // made of what a peer nobody titled was given to do: until its CLI has a title
	SupervisorTitle string    `json:"supervisor_title,omitempty"`
	TabName         string    `json:"tab_name,omitempty"`
	PreviousTabName string    `json:"previous_tab_name,omitempty"`
	ManualTab       bool      `json:"manual_tab,omitempty"`
	Changes         int       `json:"changes,omitempty"`
	NamedAt         time.Time `json:"named_at,omitempty"`
	NamedOutput     int       `json:"named_output,omitempty"`
	Failures        int       `json:"failures,omitempty"`
	LastFailure     string    `json:"last_failure,omitempty"`
	NextAttempt     time.Time `json:"next_attempt,omitempty"`
	Requested       bool      `json:"requested,omitempty"`
}

func Key(machine, session string) string {
	b, _ := json.Marshal([2]string{machine, session})
	return string(b)
}

// Terminal animation is not a native rename.
func TitleText(title string) string {
	return strings.TrimLeftFunc(strings.TrimSpace(title), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("◐◑◒◓⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏", r)
	})
}

func SameRawTitle(a, b string) bool {
	return a == b || TitleText(a) == TitleText(b)
}

// Prompt provenance proves that the title is a first-message fallback,
// even when that message does not start with a known instruction template.
// Spinner/tool and prompt presentations are not native renames.
func SameObservedTitle(before string, current proto.Session) bool {
	if SameRawTitle(before, current.Title) {
		return true
	}
	if current.TitleSource != proto.TitleSourcePrompt {
		return false
	}
	switch current.Agent {
	case "claude":
		return claudePromptFallback(before) && claudePromptFallback(current.Title)
	case "codex":
		return codexPromptFallback(before, current)
	default:
		return false
	}
}

func codexPromptFallback(before string, current proto.Session) bool {
	if !codexFallbackLabel(before) || !codexFallbackLabel(current.Title) {
		return false
	}
	return codexPlaceholder(before, current.Cwd) || codexPlaceholder(current.Title, current.Cwd) ||
		hasEllipsisPreview(before) || hasEllipsisPreview(current.Title)
}

func codexFallbackLabel(title string) bool {
	switch strings.ToLower(TitleText(title)) {
	case "claude", "claude code", "opencode", "antigravity", "pi", "persona":
		return false // a different runtime/tool is not Codex's prompt fallback
	}
	return true
}

func codexPlaceholder(title, cwd string) bool {
	plain := TitleText(title)
	switch strings.ToLower(plain) {
	case "", "codex":
		return true
	}
	return cwd != "" && plain == path.Base(strings.TrimRight(cwd, "/"))
}

func hasEllipsisPreview(title string) bool {
	text := TitleText(title)
	prefix := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(text, "…"), "..."))
	return prefix != "" && prefix != text
}

func claudePromptFallback(title string) bool {
	switch strings.ToLower(TitleText(title)) {
	case "codex", "opencode", "pi", "persona":
		return false // a different runtime/tool is not Claude's prompt fallback
	}
	return true
}

// Prompt provenance identifies copied or truncated first user messages without
// reading every transcript on the list path. Auto/runtime titles need text evidence.
func BadSessionName(c proto.Session) bool {
	return BadName(c.Title, c.Cwd) || c.TitleSource == proto.TitleSourcePrompt && claudePromptFallback(c.Title)
}

// Bad names are recognizable placeholders or instruction scaffolding, not arbitrary short names.
func BadName(title, cwd string) bool {
	title = strings.TrimSpace(title)
	plain := TitleText(title)
	return utf8.RuneCountInString(plain) > TitleRunes || placeholder(plain, cwd) ||
		strings.ContainsAny(title, "\r\n") || strings.HasPrefix(title, "## ") || Opening(plain) || asked(plain)
}

// placeholder reports whether title is what a session is listed under before anything named it.
func placeholder(title, cwd string) bool {
	plain := TitleText(title)
	// i18n-ignore: Observed native placeholder labels, matched as data rather than UI copy.
	return slices.Contains([]string{"", "claude", "claude code", "codex", "opencode", "antigravity", "pi", "persona", "guest", "new chat", "new conversation", "untitled", "new session", "新对话", "新会话", "無題"}, strings.ToLower(plain)) ||
		cwd != "" && plain == path.Base(strings.TrimRight(cwd, "/"))
}

// asked reports whether title begins as a first message does and a title about one may as well: a hint of where a title is
// from, and nothing against one that somebody gave.
func asked(title string) bool {
	low := strings.ToLower(title)
	return slices.ContainsFunc([]string{"/loop", "/goal", "ultrathink", "ultracode", "task:", "任务：", "任务:", "读 "}, // i18n-ignore: match instruction-template data
		func(prefix string) bool { return strings.HasPrefix(low, prefix) })
}

// scopeHead opens the message that starts a peer whose creator gave it a scope (prompts/agents/a2a_message).
const scopeHead = "Assigned scope "

// Opening reports whether title is the beginning of an instruction, which is what a CLI calls a session until it has a
// name, and never one.
func Opening(title string) bool {
	low := strings.ToLower(TitleText(title))
	// i18n-ignore: Instruction-template openings must match the original text.
	for _, prefix := range []string{
		"用中文工作", "用中文汇报", "请全程", "请用", "请检查", "请帮", "请在", "请给", "请把", "请将", "请对", "请按", "请修", "请提供", "请执行", "请完成", "请实现", "请查", "请先", "请你", "你是", "你需要", "帮我", "帮忙", "参考已有", "这个如果", "执行一次", "## 需求", "## 任务", "这是一次只读", "这是一次技术验收", // i18n-ignore: match instruction-template data
		"<system-reminder", "<persona-context",
		strings.ToLower(scopeHead), "expected deliverable", "the managed input turn limit", "(persona:", "reply in english", "reply in chinese", "reply in simplified chinese",
		"work in chinese", "please ", "you are ", "you need to ", "could you ", "can you ", "## task", "this is a read-only", // i18n-ignore: match instruction-template data
	} {
		if strings.HasPrefix(low, strings.ToLower(prefix)) {
			return true
		}
	}
	return false
}

// Name is what title says as a name: itself, "" for the beginning of an instruction, and for that of a peer the scope it
// was started with. Every copy of an Agent's title is read through it.
func Name(title string) string {
	if scope, ok := strings.CutPrefix(TitleText(title), scopeHead); ok {
		title = textfmt.Clause(scope, TitleRunes-1)
	}
	if Opening(title) {
		return ""
	}
	return title
}

// Snapshot is the title a to-do keeps for its Agent, now that its session is called c.Title. What its owner calls it is kept
// as it is. A placeholder and a first message, said to be one or seen to be, never take the place of a name; the beginning of
// an instruction is not kept at all, and neither is the spinner of a terminal's title, which each list has at another turn.
func Snapshot(kept string, c proto.Session) string {
	if c.TitleManual || c.TitleSource == proto.TitleSourceManual {
		return cmp.Or(c.Title, kept)
	}
	title := TitleText(c.Title)
	name := Name(title)
	if name == "" || c.TitleSource != proto.TitleSourceRuntime && asked(name) {
		return kept
	}
	if named := !placeholder(Name(kept), c.Cwd); named && (c.TitleSource == proto.TitleSourcePrompt || name != title || placeholder(name, c.Cwd)) {
		return kept
	}
	return name
}

func KnownTitle(c proto.Session) bool {
	return c.TitleSource.String() == "auto" || c.TitleSource.String() == "prompt" || c.TitleSource.String() == "runtime"
}

func Display(r Record, c proto.Session) (title string, requested bool) {
	if r.SupervisorTitle != "" && !r.Manual && !c.TitleManual && c.TitleSource != proto.TitleSourceManual {
		return r.SupervisorTitle, false
	}
	if r.Requested && !r.Manual {
		if !SameObservedTitle(r.RawTitle, c) {
			return "", false // the native title changed since: it wins
		}
		return r.Title, r.Title != ""
	}
	if c.TitleManual || c.TitleSource.String() == "manual" {
		return "", false
	}
	if r.Title == "" && r.InitialTitle != "" {
		return r.InitialTitle, false
	}
	if r.Title == "" && r.DerivedTitle != "" && (c.TitleSource == proto.TitleSourcePrompt || BadName(c.Title, c.Cwd)) {
		return r.DerivedTitle, false
	}
	if !r.Manual && (!KnownTitle(c) || !SameObservedTitle(r.RawTitle, c)) {
		return "", false
	}
	return r.Title, false
}

// CollaborationTitle keeps sibling names distinct even when their prompts or native names have the same preview. titles are
// what there is to call the Agent in cwd by, the best first; one that is its to-do's own (parent) tells nothing apart.
func CollaborationTitle(lang i18n.Lang, ordinal int, parent, cwd string, titles ...string) string {
	prefix := i18n.T(lang, "assistant-profile.collaboration_title", i18n.Args{"number": ordinal})
	for _, title := range titles {
		if title = textfmt.OneLine(Name(title)); title != parent && !placeholder(title, cwd) {
			return prefix + " · " + textfmt.Clip(title, TitleRunes-1)
		}
	}
	return prefix
}

func legacySupervisorTitle(title string) bool {
	switch strings.TrimSpace(title) {
	case "Persona 工作报告规范", "Persona 工作报告格式规范", "Persona 工作报告模板规范": // i18n-ignore: historical persisted names
		return true
	}
	return false
}

func EligibleSupervisorRepair(row proto.Session, r Record) bool {
	return !row.Assistant && !row.Archived && !row.TitleManual && row.TitleSource != proto.TitleSourceManual &&
		!r.Manual && !r.ManualTab && !r.Requested && !r.NamedAt.IsZero() && r.SupervisorTitle == "" &&
		(legacySupervisorTitle(r.Title) || legacySupervisorTitle(r.TabName))
}
