package bricks

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Effects that require approval under the default policy (hookReason.Why).
const (
	whyRunsCommand    = "runs_a_command"
	whyPosts          = "posts_to_a_url"
	whyCallsExtension = "calls_an_extension"
	whyRewrites       = "rewrites_input"
	whyAddsContext    = "adds_model_context"
	whyContinues      = "keeps_turns_going"
	whySuppresses     = "hides_reports"
	whyWeakens        = "weakens_a_guard"
	whyCutsOff        = "comes_between_the_owner_and_agents"
	whyConsumesInbox  = "consumes_inbox_items"
)

// pendingRule is one change of a stored rule, with what it is weighed against.
type pendingRule struct {
	hookChange
	brick managerstore.ExtensionBrick
	prior *hookwire.RuleConfig
	why   []string
	same  bool // saves what is in force again
}

type hookReason struct {
	ID  string `json:"id"`
	Why string `json:"why"`
}

// hookReport is what a change, or its dry run, answers with.
type hookReport struct {
	Key              string          `json:"key"`
	DryRun           bool            `json:"dry_run,omitempty"`
	Saved            []string        `json:"saved,omitempty"`
	Removed          []string        `json:"removed,omitempty"`
	Resumed          []string        `json:"resumed,omitempty"`
	Withdrawn        []string        `json:"withdrawn,omitempty"`
	Unchanged        bool            `json:"unchanged,omitempty"`
	RequiresApproval *bool           `json:"requires_approval,omitempty"`
	Reasons          []hookReason    `json:"reasons,omitempty"`
	Applies          string          `json:"applies,omitempty"`
	RevertToken      string          `json:"revert_token,omitempty"`
	Matches          *[]eval.Outcome `json:"matches,omitempty"`
	Note             string          `json:"note,omitempty"`
}

// restricts: the rule may refuse, question or rewrite what it matches, so taking it away or changing it widens. An
// InboxReceived rule holds items back (grants), so taking one away holds nothing back.
func restricts(r hookwire.RuleConfig) bool {
	if r.Off() || r.Observes() || r.Event == hookwire.InboxReceived {
		return false
	}
	return r.Handler.Type != hookwire.Declarative || slices.Contains(
		[]hookwire.Action{hookwire.Deny, hookwire.AskOwner, hookwire.AskSupervisor, hookwire.TransformPayload}, r.Handler.Action)
}

// grants is what the rule does beyond refusing and asking: running, sending or saying something the owner has not let
// run, be sent or be said, or refusing where that takes the owner's say.
func grants(r hookwire.RuleConfig) []string {
	if r.Off() {
		return nil
	}
	h := r.Handler
	if r.Event == hookwire.InboxReceived && r.Observes() {
		return []string{whyConsumesInbox}
	}
	switch h.Type {
	case hookwire.Command:
		return []string{whyRunsCommand}
	case hookwire.HTTP:
		return []string{whyPosts}
	case hookwire.Extension:
		return []string{whyCallsExtension}
	}
	// Filing an item or lowering its tier keeps it from the owner, and a filed push from the main conversation.
	if r.Event == hookwire.InboxReceived {
		if holdsBack(h) {
			return []string{whyCutsOff}
		}
		return nil
	}
	var out []string
	switch h.Action {
	case hookwire.TransformPayload:
		out = append(out, whyRewrites)
	case hookwire.ContinueTurn:
		out = append(out, whyContinues)
	case hookwire.Suppress:
		out = append(out, whySuppresses)
	}
	if len(h.InjectContext) > 0 || len(h.EmitMessages) > 0 || h.Action == hookwire.InjectContext || h.Action == hookwire.EmitMessages {
		out = append(out, whyAddsContext)
	}
	// An escalation cannot be asked about, so a question for the owner refuses it like a deny.
	if h.Action == hookwire.Deny || h.Action == hookwire.AskSupervisor || h.Action == hookwire.AskOwner && r.Event == hookwire.OwnerEscalated {
		switch r.Event {
		case hookwire.TurnEnd: // a refused stop keeps the turn going
			out = append(out, whyContinues)
		case hookwire.UserInputSubmit, hookwire.InteractionRequested, hookwire.OwnerEscalated,
			hookwire.ChannelReceived, hookwire.ChannelSend:
			out = append(out, whyCutsOff)
		case hookwire.A2AReceived: // a refused report keeps a peer's news from the conversation that asked, Main's too
			out = append(out, whyCutsOff)
		}
	}
	return out
}

// holdsBack: an InboxReceived rule files the items it takes, or lowers their tier.
func holdsBack(h hookwire.HandlerConfig) bool {
	var f hookwire.InboxFiling
	return h.Action == hookwire.TransformPayload &&
		(json.Unmarshal(h.TransformPayload, &f) != nil || f.Archive || f.CooldownMS > 0 || f.Tier == "fyi" || f.Tier == "noise")
}

// whyExpands is why applying next over prior needs the owner, none when it only narrows. A nil next removes the rule, a
// nil prior adds it; a change of its description alone changes nothing that runs.
func whyExpands(prior, next *hookwire.RuleConfig) []string {
	if prior != nil && next != nil {
		was, is := *prior, *next
		was.Meta, is.Meta = nil, nil
		if body(&was) == body(&is) {
			return nil
		}
	}
	var why []string
	if prior != nil && restricts(*prior) {
		why = append(why, whyWeakens)
	}
	if next != nil {
		why = append(why, grants(*next)...)
	}
	return why
}

// card is the change's approval card: what each rule would do, what it matches, and the digest it is pinned to.
func (h *Hooks) card(ctx context.Context, call assistantwire.ToolCall, id, digest string, changes []pendingRule) proto.Interaction {
	l := h.deps.Language(ctx)
	t := func(key string, args i18n.Args) string { return i18n.T(l, "assistant-hooks."+key, args) }
	lines := []string{t("header", nil)}
	var rules []any
	onComputers := false
	for _, p := range changes {
		rule, verb := p.rule, "add"
		switch {
		case p.rule == nil:
			rule, verb = p.prior, "remove"
			rules = append(rules, map[string]string{"remove": p.id})
		case p.prior != nil:
			verb = "change"
			rules = append(rules, p.rule)
		default:
			rules = append(rules, p.rule)
		}
		if rule == nil { // a removal of a rule never approved
			lines = append(lines, t("remove_pending", i18n.Args{"name": p.id}))
			continue
		}
		name := rule.ID
		if rule.Meta != nil && rule.Meta.Title != "" {
			name = rule.Meta.Title + " (" + rule.ID + ")"
		}
		line := t(verb, i18n.Args{"name": name, "event": string(rule.Event), "effects": effectsOf(l, *rule)})
		if match, _ := json.Marshal(rule.Match); string(match) != "{}" {
			line += " " + t("match", i18n.Args{"match": string(match)})
		}
		lines = append(lines, line)
		if p.rule != nil && rule.Event == hookwire.InboxReceived && rule.Observes() {
			if c := rule.Coalesce; c != nil {
				lines = append(lines, t("inbox_batch", i18n.Args{"by": c.By, "batch": c.BatchSize()}))
				if c.Cron != "" {
					lines = append(lines, t("inbox_cron", i18n.Args{"cron": c.Cron}))
				} else {
					lines = append(lines, t("inbox_window", i18n.Args{"ms": c.WindowMS}))
				}
			} else {
				lines = append(lines, t("inbox_immediate", nil))
			}
			limits := rule.EffectiveLimits()
			lines = append(lines, t("inbox_limits", i18n.Args{"hourly": limits.MaxRunsPerHour, "concurrent": limits.MaxConcurrent}))
			if rule.Handler.Type == hookwire.Agent {
				lines = append(lines, t("inbox_wake_limit", i18n.Args{"hourly": managerstore.InboxAgentHourlyLimit}))
			}
		}
		onComputers = onComputers || rule.Handler.Type == hookwire.Command && rule.Event.Plane() == hookwire.Node
	}
	if onComputers {
		lines = append(lines, t("computers", nil))
	}
	lines = append(lines, t("digest", i18n.Args{"digest": fmt.Sprintf("%.12s", digest)}))
	input, _ := json.Marshal(map[string]any{"setting": HooksKey, "action": "set", "digest": digest, "rules": rules})
	now := h.deps.Now().UTC()
	return proto.Interaction{ID: id, MachineID: call.MachineID, SessionID: call.SessionID, Kind: proto.IxPermission,
		ToolName: "persona_settings", ToolTitle: t("title", nil), ToolInput: input, Summary: strings.Join(lines, "\n"),
		SessionTitle: "Persona", CreatedAt: now, ExpiresAt: now.Add(cardWait)}
}

// effectsOf says in the owner's words what a rule does.
func effectsOf(l i18n.Lang, rule hookwire.RuleConfig) string {
	t := func(key string, args i18n.Args) string { return i18n.T(l, "assistant-hooks."+key, args) }
	h := rule.Handler
	var parts []string
	switch h.Type {
	case hookwire.Command:
		argv := make([]string, len(h.Command))
		for i, arg := range h.Command {
			if argv[i] = arg; arg == "" || strings.ContainsAny(arg, " \t\n\"'\\$;&|<>*?()") {
				argv[i] = strconv.Quote(arg)
			}
		}
		parts = append(parts, t("runs", i18n.Args{"command": strings.Join(argv, " ")}))
	case hookwire.HTTP:
		parts = append(parts, t("posts", i18n.Args{"url": h.URL}))
	case hookwire.Extension:
		extension := h.ExtensionID
		if h.ContributionID != "" {
			extension += "/" + h.ContributionID
		}
		parts = append(parts, t("calls", i18n.Args{"extension": extension}))
	case hookwire.Agent:
		if target := h.Target; target != nil && target.Kind == "agent" {
			raw, _ := json.Marshal(target)
			parts = append(parts, t("inbox_agent", i18n.Args{"target": string(raw)}))
		} else {
			parts = append(parts, t("inbox_main", nil))
		}
		if h.Settle == "handled" {
			parts = append(parts, t("inbox_handled", nil))
		}
	default:
		switch h.Action {
		case hookwire.Deny:
			key := "denies"
			if rule.Event == hookwire.A2AReceived {
				key = "denies_report"
			}
			parts = append(parts, t(key, nil))
		case hookwire.AskOwner:
			parts = append(parts, t("asks_owner", nil))
		case hookwire.AskSupervisor:
			parts = append(parts, t("asks_supervisor", nil))
		case hookwire.TransformPayload:
			var filing hookwire.InboxFiling // zero for another event, whose rewrite is shown as written
			if rule.Event == hookwire.InboxReceived {
				_ = json.Unmarshal(h.TransformPayload, &filing)
			}
			switch {
			case filing.Archive:
				parts = append(parts, t("files_inbox", nil))
			case filing.Tier != "":
				parts = append(parts, t("tiers_inbox", i18n.Args{"tier": i18n.T(l, "assistant-inbox_chain.tier_"+filing.Tier)}))
			case filing.CooldownMS > 0:
			default:
				parts = append(parts, t("rewrites", i18n.Args{"input": textfmt.Clip(string(h.TransformPayload), 400)}))
			}
			if filing.CooldownMS > 0 {
				parts = append(parts, t("inbox_cooldown", i18n.Args{"ms": filing.CooldownMS}))
			}
		case hookwire.ContinueTurn:
			parts = append(parts, t("continues", i18n.Args{"limit": hookwire.ContinueLimit}))
		case hookwire.Suppress:
			parts = append(parts, t("suppresses", nil))
		case hookwire.Pass:
			parts = append(parts, t("passes", nil))
		}
		var said []string
		for _, c := range h.InjectContext {
			said = append(said, c.Text)
		}
		for _, m := range h.EmitMessages {
			said = append(said, m.Summary)
		}
		if len(said) > 0 {
			parts = append(parts, t("adds", i18n.Args{"text": textfmt.Clip(textfmt.OneLine(strings.Join(said, " / ")), 400)}))
		}
	}
	out := strings.Join(parts, t("and", nil))
	switch {
	case rule.Off():
		return t("off", i18n.Args{"effects": out})
	case rule.Observes():
		return t("watches", i18n.Args{"effects": out})
	}
	return out
}
