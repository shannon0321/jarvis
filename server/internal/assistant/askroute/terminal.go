package askroute

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// MaxOptions is how many choice labels a terminal question's text lists (the cards' option buttons).
const MaxOptions = 8

// TerminalQuestion is a parsed choice the supervisor can read and escalate. Never
// forward the raw screen, typed values, secrets, command approvals or a dialog with a risk (one that grants access,
// screen.RiskAccess, among them) to the model.
func TerminalQuestion(ix proto.Interaction) bool {
	d := ix.Dialog
	if ix.Kind != proto.IxScreen || ix.Private || ix.Secret || len(ix.Fields) > 0 || d == nil || strings.TrimSpace(d.Question) == "" ||
		d.Command != "" || d.Warning != "" || d.Risk != "" || d.Deadline != "" || d.DeadlineAction != "" {
		return false
	}
	return slices.ContainsFunc(d.Options, func(o screen.Option) bool { return o.Kind == "" && o.Label != "" })
}

// TerminalText is the question and its choice labels, as plain text in the
// supervisor's conversation and the bot's text fallback. A free-text row may
// contain what the user is typing, so only selectable labels are quoted.
func TerminalText(ix proto.Interaction) string {
	d := ix.Dialog
	choices := make([]string, 0, len(d.Options))
	for _, o := range d.Options {
		if o.Kind == "" && o.Label != "" {
			choices = append(choices, textfmt.Clip(textfmt.OneLine(o.Label), 60))
			if len(choices) == MaxOptions {
				break
			}
		}
	}
	question := textfmt.Clip(textfmt.OneLine(d.Question), 300)
	if len(choices) == 0 {
		return question
	}
	return question + " · " + strings.Join(choices, " / ")
}

// Routable keeps a managed Agent's questions and approvals with its parent.
// Sensitive fields and terminal access prompts require their own trusted UI.
func Routable(ix proto.Interaction, asksForInput func(proto.Interaction) bool) bool {
	return Gates(ix, asksForInput)
}

// OwnerAtOnce identifies standalone cards that always need an owner action.
func OwnerAtOnce(ix proto.Interaction) bool {
	return ix.Kind == proto.IxPermission || ix.Kind == proto.IxPlan || ix.Kind == proto.IxScreen
}

// MayDecide reports whether the direct supervisor may answer a
// permission. Not where the owner's own hook rule asks for the owner, nor a card that takes a password or a form.
func MayDecide(ix proto.Interaction) bool {
	return (ix.Kind == proto.IxPermission || ix.Kind == proto.IxPlan) && hookwire.Action(ix.HookRoute) != hookwire.AskOwner &&
		!ix.IsConnection() && !ix.Secret && len(ix.Fields) == 0 && ix.Elicitation == nil
}

// AgentPermissionPrompt reports whether ix is Claude Code's own permission prompt, as against one of Persona's gates on
// a tool call (a hook rule's route, a form, a secret, a text the owner may edit), a plan to approve or a question. A
// node from before AgentPrompt is known by the id its Claude runtime gives such a card, <session id>-<request id>; a
// gate's is made up (ix_…).
func AgentPermissionPrompt(ix proto.Interaction) bool {
	if ix.Kind != proto.IxPermission || ix.SessionID == "" || ix.Agent != "" && ix.Agent != "claude" ||
		!ix.AgentPrompt && !strings.HasPrefix(ix.ID, ix.SessionID+"-") {
		return false
	}
	return ix.HookRoute == "" && ix.ToolName != "ExitPlanMode" && !proto.IsQuestionTool(ix.ToolName) &&
		!ix.Secret && len(ix.Fields) == 0 && ix.EditableText == ""
}

// Gates reports whether a worker's card holds up its task until someone decides it, whoever that is.
func Gates(ix proto.Interaction, asksForInput func(proto.Interaction) bool) bool {
	if ix.Secret || len(ix.Fields) > 0 {
		return false
	}
	switch ix.Kind {
	case proto.IxQuestion:
		return len(ix.Questions) > 0 && !ix.IsAssistantQuestion() && asksForInput(ix)
	case proto.IxPermission, proto.IxPlan:
		return true
	case proto.IxScreen:
		return TerminalQuestion(ix)
	}
	return false
}

// TerminalChoice accepts only a displayed option on a safe choice dialog.
// The node still verifies the prompt revision before pressing any key.
func TerminalChoice(ix proto.Interaction, answers json.RawMessage) (proto.Resolution, error) {
	var choices map[string]string
	if TerminalQuestion(ix) && json.Unmarshal(answers, &choices) == nil && len(choices) == 1 {
		for _, label := range choices {
			for _, o := range ix.Dialog.Options {
				if o.Kind == "" && o.Label == label && label != "" {
					return proto.Resolution{Option: o.Key, AnsweredBy: proto.AnsweredByAssistant}, nil
				}
			}
		}
	}
	return proto.Resolution{}, fmt.Errorf("choose one listed terminal option")
}

// ScreenAnswer turns an answer to a screen card into session.keys parameters.
func ScreenAnswer(session string, d *screen.Dialog, r proto.Resolution) (map[string]any, error) {
	params := map[string]any{"session_id": session, "keys": r.Keys, "text": r.Text, "pre_keys": r.PreKeys}
	if d == nil {
		return params, nil
	}
	params["rev"] = d.Rev
	if picked := d.Option(r.Option); d.Multi && !(len(r.Options) == 0 && picked != nil && picked.Kind == screen.KindChat) {
		// Checked and sent by the node one key at a time (node/dialogmulti.go); "Chat about this" is pressed as it is.
		// An app from before multi-select cards names one option: that one alone (the free-text field: the text alone).
		options := r.Options
		if len(options) == 0 && r.Option != "" {
			if o := d.Option(r.Option); o != nil && o.Kind == "" {
				options = []string{o.Key}
			}
		}
		for _, k := range options {
			if o := d.Option(k); o == nil || o.Kind != "" {
				return nil, fmt.Errorf("the dialog has no option %q to check", k)
			}
		}
		if len(options) == 0 && strings.TrimSpace(r.Text) == "" {
			return nil, i18n.Err("hub-hub.pick_or_answer")
		}
		return map[string]any{"session_id": session, "rev": d.Rev, "multi": true, "options": options, "free_text": r.Text}, nil
	}
	if r.Option == "" {
		return params, nil
	}
	o := d.Option(r.Option)
	if o == nil {
		return nil, fmt.Errorf("the dialog has no option %q", r.Option)
	}
	params["option"] = o.Key
	if o.Kind == screen.KindTypeSomething {
		params["pre_keys"], params["keys"] = o.Keys, []string{"enter"}
	} else {
		params["keys"], params["text"], params["pre_keys"] = o.Keys, "", nil
	}
	return params, nil
}

// ScreenCardWait is how long a blocked session's screen card waits for a card its agent asks for itself: none for an
// interactive terminal's prompt (only the user can answer it), a moment for an agent whose hooks or app server send
// their own card.
func ScreenCardWait(sess proto.Session, hooks bool) time.Duration {
	switch {
	case sess.Facets != nil && sess.Facets.InteractiveTerminal != nil:
		return 0
	case sess.Agent == "codex":
		return 3 * time.Second
	case hooks:
		return 1500 * time.Millisecond
	}
	return 0
}

func ScreenCardAddress(machine string, session proto.Session) (id, terminalID string) {
	id = "scr_" + machine + "_" + session.SessionID
	if session.Facets != nil && session.Facets.InteractiveTerminal != nil {
		terminalID = session.Facets.InteractiveTerminal.ID
		id += "_" + terminalID
	}
	return id, terminalID
}

func TrimScreen(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n "), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}
