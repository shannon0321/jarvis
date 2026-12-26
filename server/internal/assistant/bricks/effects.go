package bricks

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// Why a change waits on the owner's card (Reason.Why), and what is worth a word without one (Warning.Why).
const (
	whyGains        = "gains"         // a kind may call a tool it could not
	whyAsksLess     = "asks_less"     // a call that waited for the owner no longer does
	whyReachesLater = "reaches_later" // a selector may give a tool added later more than it had
	whyNamed        = "named_in_rules"
	whyFloor        = "floor_tool"
	whyUnknown      = "unknown_tool"
)

// report is what a change, or its dry run, answers with.
type report struct {
	Key              string `json:"key"`
	DryRun           bool   `json:"dry_run,omitempty"`
	Saved            bool   `json:"saved,omitempty"`
	Unchanged        bool   `json:"unchanged,omitempty"`
	Withdrawn        string `json:"withdrawn_digest,omitempty"`
	RequiresApproval *bool  `json:"requires_approval,omitempty"`
	Revision         int64  `json:"revision,omitempty"`
	Digest           string `json:"digest,omitempty"`
	Applies          string `json:"applies,omitempty"`
	RevertToken      string `json:"revert_token,omitempty"`
	effects
}

type effects struct {
	Reasons  []reason   `json:"reasons,omitempty"`
	Roles    []RoleDiff `json:"roles,omitempty"`
	Warnings []warning  `json:"warnings,omitempty"`
	// derived are the derived roles weighed, by id, for the names a card gives them.
	derived map[string]View
}

type reason struct {
	Role     string `json:"role"`
	Why      string `json:"why"`
	Tool     string `json:"tool,omitempty"`
	Selector string `json:"selector,omitempty"`
}

type warning struct {
	Role     string `json:"role"`
	Why      string `json:"why"`
	Tool     string `json:"tool,omitempty"`
	Selector string `json:"selector,omitempty"`
	Source   string `json:"source,omitempty"`
}

// RoleDiff is what changes for one kind of conversation, and what it then declares up front.
type RoleDiff struct {
	Role string `json:"role"`
	// Base and Title are a derived role's: the built-in kind it varies and its name for people.
	Base         string    `json:"base,omitempty"`
	Title        string    `json:"title,omitempty"`
	Added        []string  `json:"added,omitempty"`
	Removed      []string  `json:"removed,omitempty"`
	NowEager     []string  `json:"now_eager,omitempty"`
	NowLazy      []string  `json:"now_lazy,omitempty"`
	AsksFirst    []string  `json:"asks_first,omitempty"`
	NoLongerAsks []string  `json:"no_longer_asks,omitempty"`
	Declared     *declared `json:"declared,omitempty"`
}

// declared is what a kind's up-front declarations weigh. Antigravity takes only so much; the rest wait behind
// persona_call.
type declared struct {
	EagerBytesBefore int      `json:"eager_bytes_before"`
	EagerBytes       int      `json:"eager_bytes"`
	AgyBytes         int      `json:"agy_bytes"`
	AgyLimit         int      `json:"agy_limit_bytes"`
	AgyOverflow      []string `json:"agy_overflow,omitempty"`
}

// receipt is a change's answer as persona_settings words the others'.
func receipt(r report) string {
	r.Key = Key
	return "receipt: " + marshal(r)
}

func (r RoleDiff) changes() bool {
	return len(r.Added)+len(r.Removed)+len(r.NowEager)+len(r.NowLazy)+len(r.AsksFirst)+len(r.NoLongerAsks) > 0
}

// weigh compares what every kind gets before and after, and finds why it needs the owner and what to warn of.
func (d *Domain) weigh(ctx context.Context, before, after string) (effects, error) {
	was, err := d.deps.Policy.Views(ctx, before)
	if err != nil {
		return effects{}, err
	}
	is, err := d.deps.Policy.Views(ctx, after)
	if err != nil {
		return effects{}, err
	}
	var out effects
	named := func(v View) {
		if v.Base == "" {
			return
		}
		if out.derived == nil {
			out.derived = map[string]View{}
		}
		out.derived[v.Role] = v
	}
	for _, next := range is {
		named(next)
		prev, found := viewOf(was, next.Role)
		if !found && next.Base != "" {
			prev, _ = viewOf(was, next.Base) // a new derived role is weighed against the kind it varies
		}
		diff := CompareViews(prev, next)
		if diff == nil {
			continue
		}
		diff.Base, diff.Title = next.Base, next.Title
		for _, name := range diff.Added {
			out.Reasons = append(out.Reasons, reason{Role: next.Role, Why: whyGains, Tool: name})
		}
		for _, name := range diff.NoLongerAsks {
			out.Reasons = append(out.Reasons, reason{Role: next.Role, Why: whyAsksLess, Tool: name})
		}
		out.Roles = append(out.Roles, *diff)
		if len(diff.Removed) > 0 && d.deps.Standing != nil {
			texts := d.deps.Standing(ctx, cmp.Or(next.Base, next.Role))
			for _, name := range diff.Removed {
				for _, t := range texts {
					if mentions(t.Body, name) {
						out.Warnings = append(out.Warnings, warning{Role: next.Role, Why: whyNamed, Tool: name, Source: t.Source})
					}
				}
			}
		}
	}
	// A derived role taken away leaves its sessions their floor alone: told, never a reason for a card.
	for _, old := range was {
		if _, kept := viewOf(is, old.Role); kept || old.Base == "" {
			continue
		}
		named(old)
		if diff := CompareViews(old, View{Role: old.Role}); diff != nil {
			diff.Base, diff.Title = old.Base, old.Title
			out.Roles = append(out.Roles, *diff)
		}
	}
	known := d.deps.Policy.Known(ctx)
	later, err := d.deps.Policy.Later(before, after, known)
	if err != nil {
		return effects{}, err
	}
	for _, s := range later {
		out.Reasons = append(out.Reasons, reason{Role: s.Role, Why: whyReachesLater, Selector: s.List + " " + s.Selector})
	}
	floor, unknown, err := d.deps.Policy.Notes(after, known)
	if err != nil {
		return effects{}, err
	}
	for _, s := range floor {
		out.Warnings = append(out.Warnings, warning{Role: s.Role, Why: whyFloor, Selector: s.List + " " + s.Selector})
	}
	for _, s := range unknown {
		out.Warnings = append(out.Warnings, warning{Role: s.Role, Why: whyUnknown, Selector: s.List + " " + s.Selector})
	}
	return out, nil
}

// CompareViews reports discovery and approval changes with the same declaration budget used by the tool policy.
func CompareViews(was, is View) *RoleDiff {
	diff := RoleDiff{Role: is.Role}
	before := map[string]Tool{}
	for _, t := range was.Tools {
		before[t.Name] = t
	}
	after := map[string]bool{}
	for _, t := range is.Tools {
		after[t.Name] = true
		old, had := before[t.Name]
		if !had {
			diff.Added = append(diff.Added, t.Name)
		}
		switch {
		case t.Eager && (!had || !old.Eager):
			diff.NowEager = append(diff.NowEager, t.Name)
		case !t.Eager && had && old.Eager:
			diff.NowLazy = append(diff.NowLazy, t.Name)
		}
		switch {
		case t.Asks && (!had || !old.Asks):
			diff.AsksFirst = append(diff.AsksFirst, t.Name)
		case !t.Asks && had && old.Asks:
			diff.NoLongerAsks = append(diff.NoLongerAsks, t.Name)
		}
	}
	for _, t := range was.Tools {
		if !after[t.Name] {
			diff.Removed = append(diff.Removed, t.Name)
		}
	}
	if !diff.changes() && was.EagerBytes == is.EagerBytes && was.AgyBytes == is.AgyBytes && slices.Equal(was.Overflow, is.Overflow) {
		return nil
	}
	diff.Declared = &declared{EagerBytesBefore: was.EagerBytes, EagerBytes: is.EagerBytes, AgyBytes: is.AgyBytes,
		AgyLimit: toolpriority.AgyDeclareBytes, AgyOverflow: is.Overflow}
	return &diff
}

// mentions: text names the tool as a word of its own.
func mentions(text, name string) bool {
	word := func(b byte) bool { return b == '_' || b >= '0' && b <= '9' || b|0x20 >= 'a' && b|0x20 <= 'z' }
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		if (start == 0 || !word(text[start-1])) && (end == len(text) || !word(text[end])) {
			return true
		}
		from = start + 1
	}
}

func viewOf(views []View, role string) (View, bool) {
	if i := slices.IndexFunc(views, func(v View) bool { return v.Role == role }); i >= 0 {
		return views[i], true
	}
	return View{}, false
}

// lines are what each kind gains and loses, in the owner's words.
func (d *Domain) lines(ctx context.Context, e effects) []string {
	l := d.deps.Language(ctx)
	t := func(key string, args i18n.Args) string { return i18n.T(l, "assistant-tool_policy."+key, args) }
	lines := []string{t("header", nil)}
	role := func(name string) string {
		if v, ok := e.derived[name]; ok {
			return t("role_derived", i18n.Args{"name": cmp.Or(v.Title, name), "base": t("role_"+v.Base, nil)})
		}
		return t("role_"+name, nil)
	}
	line := func(key, kind string, names []string) {
		if len(names) > 0 {
			lines = append(lines, t(key, i18n.Args{"role": role(kind), "tools": strings.Join(names, ", ")}))
		}
	}
	for _, r := range e.Roles {
		line("gains", r.Role, r.Added)
		line("asks_less", r.Role, r.NoLongerAsks)
	}
	later := map[string][]string{}
	var kinds []string
	for _, r := range e.Reasons {
		if r.Why == whyReachesLater {
			if later[r.Role] == nil {
				kinds = append(kinds, r.Role)
			}
			later[r.Role] = append(later[r.Role], r.Selector)
		}
	}
	for _, kind := range kinds {
		line("later", kind, later[kind])
	}
	for _, r := range e.Roles {
		line("loses", r.Role, r.Removed)
		line("asks", r.Role, r.AsksFirst)
		line("eager", r.Role, r.NowEager)
		line("lazy", r.Role, r.NowLazy)
	}
	var named []string
	for _, w := range e.Warnings {
		if w.Why == whyNamed && !slices.Contains(named, w.Tool) {
			named = append(named, w.Tool)
		}
	}
	if len(named) > 0 {
		lines = append(lines, t("named", i18n.Args{"tools": strings.Join(named, ", ")}))
	}
	return lines
}

// card is the change's approval card: exactly what each kind gains and loses, and the digest it is pinned to.
func (d *Domain) card(ctx context.Context, call assistantwire.ToolCall, id, digest string, e effects) proto.Interaction {
	l := d.deps.Language(ctx)
	t := func(key string, args i18n.Args) string { return i18n.T(l, "assistant-tool_policy."+key, args) }
	lines := append(d.lines(ctx, e), t("digest", i18n.Args{"digest": fmt.Sprintf("%.12s", digest)}))
	input, _ := json.Marshal(map[string]string{"setting": Key, "action": "set", "digest": digest})
	now := d.deps.Now().UTC()
	return proto.Interaction{ID: id, MachineID: call.MachineID, SessionID: call.SessionID, Kind: proto.IxPermission,
		ToolName: "persona_settings", ToolTitle: t("title", nil), ToolInput: input, Summary: strings.Join(lines, "\n"),
		SessionTitle: "Persona", CreatedAt: now, ExpiresAt: now.Add(cardWait)}
}
