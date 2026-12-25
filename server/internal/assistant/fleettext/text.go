// Package fleettext rewrites the node's Chinese session wording (activity lines, stand-in senders, start errors) into the
// user's language. It imports neither the assistant root nor a sibling domain.
package fleettext

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// The node writes a session's activity, a background command's stand-in and a queued message's sender in Chinese
// (internal/transcript): it does not know the user's language. The session lists the apps get have them in the user's
// language (AGENTS/protocol/i18n.md); zh-Hans, and anything not recognized (an older or newer node's wording), go out as the node
// wrote them. The transcripts' own lines the hub rewrites for each app (hub/transcript_text.go).

const transcriptNS = "hub-transcript_text."

func tt(l i18n.Lang, key string, args ...i18n.Args) string {
	return i18n.T(l, transcriptNS+key, args...)
}

// fromName is the sender's name in l when it is the node's stand-in for a sender without one.
func fromName(l i18n.Lang, from string) string {
	switch from {
	case transcript.FromSession:
		return tt(l, "from_session")
	case "队友": // i18n-ignore: matches the node's own wording
		return tt(l, "from_teammate")
	}
	return from
}

// ---- a session's activity, background tasks and queue ----

// activityLen is transcript's: an activity is one short line on a task card.
const activityLen = 40

// activityText is transcript.Activity's line in l; one it does not know stays as it is.
func activityText(l i18n.Lang, s string) string {
	if key, _ := transcript.ActivityKey(s); key != "" {
		return tt(l, key)
	}
	verb, what, ok := strings.Cut(s, " ")
	if !ok || what == "" {
		return s
	}
	key, isVerb := transcript.ActivityKey(verb)
	if !isVerb {
		return s
	}
	out := tt(l, key+"_what", i18n.Args{"what": what})
	if r := []rune(out); len(r) > activityLen {
		out = strings.TrimSuffix(string(r[:activityLen-1]), "…") + "…"
	}
	return out
}

// queuedFrom starts a queued message another session sent (transcript/user_text.go applyQueue).
const queuedFrom = "【来自 " // i18n-ignore: matches the node's own wording

// runtimeFailureText is a runtime session's last words in l when they are its bridge's own for an agent that stopped on
// a failure (transcript.RuntimeError…: Paseo's, #8133); its agent's own words stay as they are.
func runtimeFailureText(l i18n.Lang, s string) string {
	if s == transcript.RuntimeError {
		return tt(l, "runtime_error")
	}
	if cause, ok := strings.CutPrefix(s, transcript.RuntimeErrorLead); ok {
		return tt(l, "runtime_error_cause", i18n.Args{"error": cause})
	}
	return s
}

// LocalizeSession rewrites s's node-written lines in l: its activity, a runtime bridge's last words for a failure, a
// the sender of a queued message, what its workflow agents' and subagents'
// latest tool calls do. The node's slices are shared: changed ones are copied.
func LocalizeSession(l i18n.Lang, s *proto.Session) {
	if l == i18n.ZhHans || !i18n.Valid(l) {
		return
	}
	s.Activity = activityText(l, s.Activity)
	if s.SourceKind == proto.SourceRuntime {
		s.LastText = runtimeFailureText(l, s.LastText)
	}
	localizeWorkflows(l, s)
	localizeSubagents(l, s)
	s.ReadOnlyReason = claudeLiveText(l, s.ReadOnlyReason)
	s.AttentionReason = claudeLiveText(l, s.AttentionReason)
	copied := false
	for i, q := range s.Queued {
		rest, ok := strings.CutPrefix(q, queuedFrom)
		if !ok {
			continue
		}
		from, body, ok := strings.Cut(rest, "】") // i18n-ignore: matches the node's own wording
		if !ok {
			continue
		}
		if !copied {
			s.Queued, copied = append([]string(nil), s.Queued...), true
		}
		s.Queued[i] = tt(l, "queued_from", i18n.Args{"from": fromName(l, from)}) + body
	}
}

// localizeWorkflows rewrites the summary of each workflow agent's latest tool call (transcript.Activity's line, as a
// session's activity) in l, copying the workflows, agents and tools it changes.
func localizeWorkflows(l i18n.Lang, s *proto.Session) {
	copied := false
	for i := range s.Workflows {
		var agents []proto.WorkflowAgent
		for j, a := range s.Workflows[i].Agents {
			if a.LatestTool == nil {
				continue
			}
			sum := activityText(l, a.LatestTool.Summary)
			if sum == a.LatestTool.Summary {
				continue
			}
			if agents == nil {
				agents = append([]proto.WorkflowAgent(nil), s.Workflows[i].Agents...)
			}
			agents[j].LatestTool = localizedTool(a.LatestTool, sum)
		}
		if agents == nil {
			continue
		}
		if !copied {
			s.Workflows, copied = append([]proto.Workflow(nil), s.Workflows...), true
		}
		s.Workflows[i].Agents = agents
	}
}

// localizeSubagents rewrites the summary of each subagent's latest tool call (the same activity line, #5602) in l,
// copying the subagents and tools it changes.
func localizeSubagents(l i18n.Lang, s *proto.Session) {
	copied := false
	for i, a := range s.Subagents {
		if a.LastTool == nil {
			continue
		}
		sum := activityText(l, a.LastTool.Summary)
		if sum == a.LastTool.Summary {
			continue
		}
		if !copied {
			s.Subagents, copied = append([]proto.Subagent(nil), s.Subagents...), true
		}
		s.Subagents[i].LastTool = localizedTool(a.LastTool, sum)
	}
}

// localizedTool is a copy of t (its call id and name kept) with summary for its summary.
func localizedTool(t *proto.WorkflowTool, summary string) *proto.WorkflowTool {
	c := *t
	c.Summary = summary
	return &c
}

// claudeLiveTexts are what the node says about a Claude session outside Persona's terminals (proto/claudelive.go),
// with their keys. The pre-#5965 attention sentence stays as an alias so an older node is still localized (#5965).
var claudeLiveTexts = map[string]string{
	proto.ReadOnlyClaudeBg:                  "read_only_claude_bg",
	proto.ReadOnlyClaudeNoInbox:             "read_only_claude_no_inbox",
	proto.ReadOnlyClaudeInbox:               "read_only_claude_inbox",
	proto.AttentionClaudeComputer:           "attention_claude_computer",
	proto.AttentionClaudeComputerBefore5965: "attention_claude_computer",
	proto.AttentionClaudeAnswer:             "attention_claude_answer",
}

// claudeLiveText is one of them in l; anything else stays as it is.
func claudeLiveText(l i18n.Lang, s string) string {
	if key, ok := claudeLiveTexts[s]; ok {
		return tt(l, key)
	}
	return s
}

// StartErrorText is a failed start's start_error in l: for a start the node refused with a code the hub words itself
// (a launcher or claude the new tab's shell does not have, node/shellmiss.go, #1642) that sentence, naming machine,
// for every app in the user's language; else the node's text as it is. The code and its details stay on the session.
func StartErrorText(l i18n.Lang, machine string, s proto.Session) string {
	if s.StartErrorCode == "" {
		return s.StartError
	}
	data := map[string]any{"machine_name": machine}
	for k, v := range s.StartErrorArgs {
		data[k] = v
	}
	if text := apierr.Sentence(l, s.StartErrorCode, data); text != "" {
		return text
	}
	return s.StartError
}

// TabSlug keeps what a tab name may be: lowercase ASCII letters and digits, single hyphens, at most 24 characters.
func TabSlug(s string) string {
	if i := strings.IndexByte(strings.TrimSpace(s), '\n'); i > 0 {
		s = strings.TrimSpace(s)[:i]
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ' || r == '/':
			dash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	return strings.Trim(b.String()[:min(b.Len(), 24)], "-")
}
