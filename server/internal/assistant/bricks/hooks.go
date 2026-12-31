package bricks

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/pasteparse"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	// HooksKey is persona_settings' key of the owner's stored lifecycle hooks.
	HooksKey = "hooks"
	// HooksFile is where export writes the stored hooks and import reads them, in Persona's home on the manager. It is
	// no hooks file: nothing runs it until import takes it.
	HooksFile  = "hooks.json"
	hookRevert = "hk1."
	// storeWait bounds a read or a write of the stored hooks made for no caller's context.
	storeWait = 5 * time.Second
)

// HookStore keeps the rules, one brick each (db.DB).
type HookStore interface {
	ExtensionBricks(ctx context.Context, kind string) ([]managerstore.ExtensionBrick, error)
	StageExtensionBrick(ctx context.Context, kind, id, body, cardID string, revision int64) (managerstore.ExtensionBrick, error)
	DiscardExtensionBrick(ctx context.Context, kind, id, cardID string) error
	ApplyExtensionBricks(ctx context.Context, kind string, changes []managerstore.BrickChange) error
	PauseExtensionBrick(ctx context.Context, kind, id, by, reason string, revision int64) (bool, error)
}

// HookDependencies are what the stored hooks need of the manager.
type HookDependencies struct {
	Store func() HookStore // nil: no database
	// Main: the call is the main conversation's own.
	Main    func(context.Context, assistantwire.ToolCall) bool
	Approve func(context.Context, proto.Interaction, approvalops.Operation) (approvalops.Outcome, error)
	// Preview matches an invocation against the manager's rules with these in place of the stored ones; nothing runs.
	Preview   func(hookwire.Invocation, []eval.Stored) []eval.Outcome
	Language  func(context.Context) i18n.Lang
	Home      string
	Now       func() time.Time
	CheckCron func(string) error
	Random    func() string
	Logf      func(string, ...any)
}

// Hooks is persona_settings' hooks key and the store's rules the hook engine runs.
type Hooks struct {
	deps     HookDependencies
	revision atomic.Uint64
	mu       sync.Mutex
	kept     []eval.Stored
	keptAt   uint64
	read     bool
	cards    map[string]bool // the cards this process raised and can still apply
	changed  func()          // told of each change of the stored rules (OnChange)
}

func NewHooks(deps HookDependencies) *Hooks { return &Hooks{deps: deps, cards: map[string]bool{}} }

// Revision moves with every change of the stored rules.
func (h *Hooks) Revision() uint64 { return h.revision.Load() }

func (h *Hooks) moved() {
	h.revision.Add(1)
	if h.changed != nil {
		h.changed()
	}
}

// OnChange has f run after each change of the stored rules, for a host that compiles them ahead of what they judge. It
// is set before the hooks are used.
func (h *Hooks) OnChange(f func()) { h.changed = f }

// Moved is for a change to the stored rules made another way (Settings' pause): they are read again.
func (h *Hooks) Moved() { h.moved() }

// Rules are the stored rules in force: approved, and not paused by the owner. One the breaker paused stays, marked, so a
// closed gate keeps refusing.
func (h *Hooks) Rules() ([]eval.Stored, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	revision := h.revision.Load()
	if h.read && h.keptAt == revision {
		return h.kept, nil
	}
	st := h.deps.Store()
	if st == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeWait)
	defer cancel()
	rows, err := st.ExtensionBricks(ctx, managerstore.BrickHook)
	if err != nil {
		return nil, err
	}
	var rules []eval.Stored
	for _, b := range rows {
		if !b.Approved() || b.Paused && b.PausedBy != "breaker" {
			continue
		}
		rule, _, err := eval.DecodeRule(json.RawMessage(b.Body))
		if err != nil {
			h.deps.Logf("hooks: stored rule %q is off: %v", b.ID, err)
			continue
		}
		s := eval.Stored{Rule: rule, Revision: b.Revision}
		if b.Paused {
			s.Tripped = b.PausedReason
			if s.Tripped == "" {
				s.Tripped = "the breaker paused it"
			}
		}
		rules = append(rules, s)
	}
	h.kept, h.keptAt, h.read = rules, revision, true
	return rules, nil
}

// Trip keeps a stored rule the breaker paused paused, while its definition is the one that failed, and says whether it
// did.
func (h *Hooks) Trip(id string, revision int64, why string) bool {
	st := h.deps.Store()
	if st == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeWait)
	defer cancel()
	changed, err := st.PauseExtensionBrick(ctx, managerstore.BrickHook, id, "breaker", why, revision)
	if err != nil {
		h.deps.Logf("hooks: keep %s paused: %v", id, err)
		return false
	}
	if changed {
		h.moved()
	}
	return changed
}

func (h *Hooks) Key() string { return HooksKey }

func (h *Hooks) Setting() assistantwire.Setting {
	return assistantwire.Setting{Key: HooksKey, Title: "Lifecycle hooks", Actions: []string{"get", "set", "add", "remove", "revert", "import", "export"},
		About: "rules run at lifecycle events: deny or ask about a tool call, run a command, post to a webhook",
		Value: "one rule, or a hooks.json document (describe it first)", DryRun: assistantwire.DryRunSupported}
}

// Owns says whether a revert_token is one of the hooks'.
func (h *Hooks) Owns(value json.RawMessage) bool {
	var token string
	return json.Unmarshal(value, &token) == nil && strings.HasPrefix(token, hookRevert)
}

type hookArgs struct {
	Action string          `json:"action"`
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	ID     string          `json:"id"`
	DryRun bool            `json:"dry_run"`
}

// Tool is persona_settings for the hooks key, every action.
func (h *Hooks) Tool(ctx context.Context, call assistantwire.ToolCall, raw json.RawMessage) proto.ToolResult {
	var a hookArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return proto.TextResult(fmt.Sprintf("invalid arguments: %v", err), true)
	}
	if a.Key != "" && a.Key != HooksKey {
		return proto.TextResult("that revert_token is hooks'", true)
	}
	writes := slices.Contains([]string{"set", "add", "remove", "revert", "import"}, a.Action)
	if (writes && !a.DryRun || a.Action == "export") && !h.deps.Main(ctx, call) {
		return proto.TextResult("only the main conversation may change the hooks or export them", true)
	}
	var text string
	var err error
	switch a.Action {
	case "", "list":
		text, err = h.list(ctx)
	case "describe":
		text = prompts.SettingsHooks()
	case "get":
		text, err = h.get(ctx, idOf(a))
	case "set", "add":
		var doc hookDocument
		if doc, err = readDocument(a.Value); err != nil {
			var found faults
			found.add("$", err)
			err = found.err()
			break
		}
		text, err = h.change(ctx, call, doc.changes(), a.Action == "add", a.DryRun, doc.Invocation, doc.at)
	case "remove":
		id := idOf(a)
		if id == "" {
			err = errors.New("remove takes the rule's id")
			break
		}
		text, err = h.change(ctx, call, []hookChange{{id: id}}, false, a.DryRun, nil, hookDocument{single: true}.at)
	case "revert":
		var changes []hookChange
		if changes, err = revertedHooks(a.Value); err == nil {
			text, err = h.change(ctx, call, changes, false, a.DryRun, nil, hookDocument{}.at)
		}
	case "import":
		var doc hookDocument
		if doc, err = h.readFile(); err == nil {
			text, err = h.change(ctx, call, doc.changes(), false, a.DryRun, nil, doc.at)
		}
	case "export":
		text, err = h.export(ctx)
	default:
		err = errors.New("hooks takes list, describe, get, set, add, remove, revert, import and export")
	}
	if err != nil {
		if res, ok := refused(HooksKey, a.DryRun, err); ok {
			return res
		}
		return proto.TextResult(i18n.English(err), true)
	}
	return proto.TextResult(text, false)
}

func idOf(a hookArgs) string {
	if a.ID != "" {
		return a.ID
	}
	var id string
	if json.Unmarshal(a.Value, &id) == nil {
		return id
	}
	var object struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(a.Value, &object)
	return object.ID
}

// hookDocument is a hooks.json document; Invocation is a dry run's synthetic one.
type hookDocument struct {
	Version    int               `json:"version"`
	Hooks      []json.RawMessage `json:"hooks"`
	Invocation *hookInvocation   `json:"invocation,omitempty"`
	// single: one rule was sent, not a document of them.
	single bool
}

// at is the place of the document's i-th rule.
func (d hookDocument) at(i int) string {
	if d.single {
		return "$"
	}
	return fmt.Sprintf("$.hooks[%d]", i)
}

type hookInvocation struct {
	Timestamp time.Time               `json:"timestamp"`
	Event     hookwire.Event          `json:"event"`
	Session   hookwire.SessionContext `json:"session"`
	Payload   json.RawMessage         `json:"payload"`
}

// readDocument takes one rule, or a document of rules.
func readDocument(value json.RawMessage) (hookDocument, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(value, &keys); err != nil {
		return hookDocument{}, errors.New("hooks take one rule or a document of rules: describe the key")
	}
	if _, document := keys["hooks"]; !document {
		if _, invocation := keys["invocation"]; !invocation {
			return hookDocument{Version: 1, Hooks: []json.RawMessage{value}, single: true}, nil
		}
	}
	var doc hookDocument
	d := json.NewDecoder(bytes.NewReader(value))
	d.DisallowUnknownFields()
	if err := d.Decode(&doc); err != nil {
		return doc, err
	}
	if doc.Version != 1 {
		return doc, errors.New(`a document of rules has "version": 1`)
	}
	return doc, nil
}

// hookChange is what a write asks of one rule: rule nil removes id.
type hookChange struct {
	id   string
	raw  json.RawMessage
	rule *hookwire.RuleConfig
}

func (d hookDocument) changes() []hookChange {
	out := make([]hookChange, len(d.Hooks))
	for i, raw := range d.Hooks {
		out[i] = hookChange{raw: raw}
	}
	return out
}

// switched reads a write that only turns one of Persona's own rules on or off, {"id","enabled"} with or without the
// rule's event, as that rule with the switch: the whole rule is checked, stored and shown on the owner's card.
func switched(raw json.RawMessage) (json.RawMessage, error) {
	var want struct {
		ID      string         `json:"id"`
		Event   hookwire.Event `json:"event"`
		Enabled *bool          `json:"enabled"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&want) != nil || want.Enabled == nil || !strings.HasPrefix(want.ID, "builtin/") {
		return raw, nil
	}
	var own []string
	for _, rule := range eval.Templates() {
		own = append(own, rule.ID)
		if rule.ID != want.ID {
			continue
		}
		if want.Event != "" && want.Event != rule.Event {
			return nil, fmt.Errorf("%s is an %s rule", rule.ID, rule.Event)
		}
		rule.Enabled = want.Enabled
		return json.RawMessage(body(&rule)), nil
	}
	return nil, fmt.Errorf("there is no built-in rule %q; Persona's are %s", want.ID, strings.Join(own, ", "))
}

// check reads every rule of a change strictly, each once. at names the place of the i-th.
func (h *Hooks) check(changes []hookChange, at func(int) string) error {
	seen := map[string]bool{}
	var found faults
	for i, c := range changes {
		if c.raw != nil {
			rule, err := checkRule(c.raw)
			if err != nil {
				found.add(at(i), err)
				continue
			}
			if c := rule.Coalesce; c != nil && c.Cron != "" {
				if h.deps.CheckCron == nil {
					return errors.New("this manager does not validate Inbox cron schedules")
				}
				if err := h.deps.CheckCron(c.Cron); err != nil {
					found.add(at(i), fmt.Errorf("%s: coalesce.cron: %w", rule.ID, err))
					continue
				}
			}
			changes[i].id, changes[i].rule = rule.ID, &rule
		}
		if seen[changes[i].id] {
			found.add(at(i), fmt.Errorf("%s: a document holds each id once", changes[i].id))
		}
		seen[changes[i].id] = true
	}
	return found.err()
}

func checkRule(raw json.RawMessage) (hookwire.RuleConfig, error) {
	written, err := switched(raw)
	if err != nil {
		return hookwire.RuleConfig{}, err
	}
	rule, err := eval.CheckRule(written)
	if err != nil {
		return hookwire.RuleConfig{}, err
	}
	return rule, noSecrets(rule)
}

// noSecrets refuses a secret written into a rule: it would be kept and shown as written.
func noSecrets(rule hookwire.RuleConfig) error {
	refused := fmt.Errorf("%s: a secret does not belong in a rule: keep it where the command reads it", rule.ID)
	if t := rule.Handler.Target; t != nil && (pasteparse.SecretValue(t.Prompt) || pasteparse.SecretValue(t.ReuseKey)) {
		return refused
	}
	args := rule.Handler.Command
	for i, arg := range args {
		if pasteparse.SecretValue(arg) {
			return refused
		}
		name, value, joined := strings.Cut(arg, "=")
		if !strings.HasPrefix(name, "-") || !slices.ContainsFunc(pasteparse.NameWords(strings.TrimLeft(name, "-")),
			func(w string) bool { return slices.Contains(pasteparse.OptionWords, w) }) {
			continue
		}
		if !joined && i+1 < len(args) {
			value = args[i+1]
		}
		if value != "" && !strings.HasPrefix(value, "$") && !strings.HasPrefix(value, "op://") && !strings.HasPrefix(value, "-") {
			return refused
		}
	}
	if at, err := url.Parse(rule.Handler.URL); err == nil {
		for name, values := range at.Query() {
			if pasteparse.HoldsSecretWord(name) || slices.ContainsFunc(values, pasteparse.SecretValue) {
				return refused
			}
		}
	}
	return nil
}

// stored is the rules' bricks by id.
func (h *Hooks) stored(ctx context.Context) (HookStore, map[string]managerstore.ExtensionBrick, error) {
	st := h.deps.Store()
	if st == nil {
		return nil, nil, errors.New("no database on this manager")
	}
	rows, err := st.ExtensionBricks(ctx, managerstore.BrickHook)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string]managerstore.ExtensionBrick, len(rows))
	for _, b := range rows {
		out[b.ID] = b
	}
	return st, out, nil
}

// approved is the rule a brick holds in force or paused, nil when it has none approved.
func approved(b managerstore.ExtensionBrick) *hookwire.RuleConfig {
	if !b.Approved() {
		return nil
	}
	rule, _, err := eval.DecodeRule(json.RawMessage(b.Body))
	if err != nil {
		return nil
	}
	return &rule
}

func body(rule *hookwire.RuleConfig) string {
	b, _ := json.Marshal(rule)
	return string(b)
}

// hookPlan is a change of stored rules, weighed and not yet made: what only narrows and what needs the owner.
type hookPlan struct {
	st                   HookStore
	bricks               map[string]managerstore.ExtensionBrick
	narrowing, expanding []pendingRule
	report               hookReport
}

// plan checks changes and weighs each against the stored rule, writing nothing. at names the place of the i-th change
// in what the caller sent.
func (h *Hooks) plan(ctx context.Context, changes []hookChange, adding, dryRun bool, at func(int) string) (hookPlan, error) {
	if err := h.check(changes, at); err != nil {
		return hookPlan{}, err
	}
	st, bricks, err := h.stored(ctx)
	if err != nil {
		return hookPlan{}, err
	}
	p := hookPlan{st: st, bricks: bricks, report: hookReport{Key: HooksKey, DryRun: dryRun}}
	var found faults
	for i, c := range changes {
		b, stored := bricks[c.id]
		prior := approved(b)
		switch {
		case adding && stored && c.rule != nil:
			found.add(at(i), fmt.Errorf("%s is there already: set changes it", c.id))
			continue
		case c.rule == nil && !stored:
			found.add(at(i), fmt.Errorf("there is no stored rule %q", c.id))
			continue
		case c.rule != nil && prior != nil && body(c.rule) == body(prior):
			// Saving what is in force again resumes a rule the breaker paused, and drops a change that waits.
			switch {
			case b.Paused && b.PausedBy == "breaker":
				p.report.Resumed = append(p.report.Resumed, c.id)
			case b.PendingDigest != "" && !approvalops.OwnerRequired(ctx): // on a marked call the change stays waiting
				p.report.Withdrawn = append(p.report.Withdrawn, c.id)
			default:
				continue
			}
			p.narrowing = append(p.narrowing, pendingRule{hookChange: c, brick: b, same: true})
			continue
		}
		rule := pendingRule{hookChange: c, brick: b, prior: prior, why: whyExpands(prior, c.rule)}
		if len(rule.why) == 0 {
			p.narrowing = append(p.narrowing, rule)
		} else {
			p.expanding = append(p.expanding, rule)
			for _, why := range rule.why {
				p.report.Reasons = append(p.report.Reasons, hookReason{ID: c.id, Why: why})
			}
		}
	}
	return p, found.err()
}

// preview matches a synthetic invocation against the rules as they would be once p applied. Nothing runs.
func (h *Hooks) preview(p *hookPlan, changes []hookChange, invocation hookInvocation) error {
	if h.deps.Preview == nil {
		return errors.New("this manager cannot try the rules")
	}
	if invocation.Timestamp.IsZero() {
		invocation.Timestamp = h.deps.Now()
	}
	matches := h.deps.Preview(hookwire.Invocation{Timestamp: invocation.Timestamp, Event: invocation.Event, Session: invocation.Session, Payload: invocation.Payload},
		h.after(p.bricks, changes))
	p.report.Matches = &matches
	p.report.Note = "matched against the manager's rules; a computer's own hooks files are not read, and nothing ran"
	return nil
}

// change applies changes, or with dryRun only says what applying them would do and, with an invocation, what would
// match it. A change that only narrows is saved at once; what needs the owner waits together on one card. On a call
// marked approvalops.OwnerRequired every change needs the owner.
func (h *Hooks) change(ctx context.Context, call assistantwire.ToolCall, changes []hookChange, adding, dryRun bool,
	invocation *hookInvocation, at func(int) string) (string, error) {
	if len(changes) == 0 && invocation == nil {
		return "", errors.New("there is no rule in that")
	}
	p, err := h.plan(ctx, changes, adding, dryRun, at)
	if err != nil {
		return "", err
	}
	st, r, narrowing, expanding := p.st, p.report, p.narrowing, p.expanding
	if dryRun {
		widens := len(expanding) > 0
		p.report.RequiresApproval = &widens
		if invocation != nil {
			if err := h.preview(&p, changes, *invocation); err != nil {
				return "", err
			}
		}
		return receiptHooks(p.report), nil
	}
	if approvalops.OwnerRequired(ctx) { // nothing is saved or resumed before the card
		expanding, narrowing, r.Resumed = append(expanding, narrowing...), nil, nil
	}
	if len(narrowing) == 0 && len(expanding) == 0 {
		r.Unchanged = true
		return receiptHooks(r), nil
	}
	if len(narrowing) > 0 {
		if err := h.write(ctx, st, narrowing, ""); err != nil {
			return "", err
		}
		h.moved() // before any card is waited for
		for _, p := range narrowing {
			if p.rule == nil {
				r.Removed = append(r.Removed, p.id)
			} else if !p.same {
				r.Saved = append(r.Saved, p.id)
			}
		}
		// The way back from what is saved now: a change that waits, or is declined, has nothing to undo.
		r.RevertToken, r.Applies = revertHooks(narrowing), "at once"
	}
	if len(expanding) == 0 {
		return receiptHooks(r), nil
	}
	return h.ask(ctx, call, st, expanding, r, revertHooks(append(slices.Clone(narrowing), expanding...)))
}

// write makes changes at once, all or none; card is the one those that waited on it must still match.
func (h *Hooks) write(ctx context.Context, st HookStore, changes []pendingRule, card string) error {
	out := make([]managerstore.BrickChange, len(changes))
	for i, p := range changes {
		out[i] = managerstore.BrickChange{ID: p.id, Revision: p.brick.Revision, Remove: p.rule == nil}
		if p.rule != nil {
			out[i].Body, out[i].Card = body(p.rule), card
		}
	}
	err := st.ApplyExtensionBricks(ctx, managerstore.BrickHook, out)
	if errors.Is(err, managerstore.ErrBrickChanged) {
		return fmt.Errorf("%w: get it and set it again", err)
	}
	return err
}

// after are the rules as they would be once changes applied, for a dry run's matching.
func (h *Hooks) after(bricks map[string]managerstore.ExtensionBrick, changes []hookChange) []eval.Stored {
	rules := map[string]eval.Stored{}
	for id, b := range bricks {
		if rule := approved(b); rule != nil && (!b.Paused || b.PausedBy == "breaker") {
			s := eval.Stored{Rule: *rule, Revision: b.Revision}
			if b.Paused {
				s.Tripped = b.PausedReason
			}
			rules[id] = s
		}
	}
	for _, c := range changes {
		if c.rule == nil {
			delete(rules, c.id)
		} else {
			rules[c.id] = eval.Stored{Rule: *c.rule}
		}
	}
	var out []eval.Stored
	for _, id := range slices.Sorted(maps.Keys(rules)) {
		out = append(out, rules[id])
	}
	return out
}

// ask keeps each widening change beside what is in force and raises one card for them all: they take effect together,
// and only when the owner allows those very definitions over the ones they were compared with. back reverts them and
// what r already saved.
func (h *Hooks) ask(ctx context.Context, call assistantwire.ToolCall, st HookStore, expanding []pendingRule, r hookReport,
	back string) (string, error) {
	card := "ix_" + h.deps.Random()
	var pins []string
	for _, p := range expanding {
		if p.rule == nil {
			pins = append(pins, "remove "+p.id+" at "+p.brick.Digest)
		} else {
			pins = append(pins, p.id+" "+managerstore.BrickDigest(body(p.rule)))
		}
	}
	digest := managerstore.BrickDigest(strings.Join(pins, "\n"))
	h.hold(card)
	discard := func(ctx context.Context) {
		h.release(card)
		for _, p := range expanding {
			if p.rule != nil {
				if err := st.DiscardExtensionBrick(ctx, managerstore.BrickHook, p.id, card); err != nil {
					h.deps.Logf("hooks: drop the change of card %s: %v", card, err)
				}
			}
		}
	}
	for _, p := range expanding {
		if p.rule == nil {
			continue
		}
		if _, err := st.StageExtensionBrick(ctx, managerstore.BrickHook, p.id, body(p.rule), card, p.brick.Revision); err != nil {
			discard(context.WithoutCancel(ctx))
			if errors.Is(err, managerstore.ErrBrickChanged) {
				return "", fmt.Errorf("%s changed meanwhile: get it and set it again", p.id)
			}
			return "", err
		}
	}
	op := approvalops.Operation{NativeOnly: true, Replacement: HooksKey,
		Denied:     "The owner declined: those hooks are unchanged.",
		Unanswered: "The owner did not answer: those hooks are unchanged.",
		Apply: func(ctx context.Context, answer proto.Resolution) (string, error) {
			if !answer.UserAllowed() {
				return "", approvalops.ErrStale
			}
			err := h.write(ctx, st, expanding, card)
			if errors.Is(err, managerstore.ErrBrickChanged) {
				return "", fmt.Errorf("%w: %w", approvalops.ErrStale, err)
			}
			if err != nil {
				return "", err
			}
			h.moved()
			h.release(card)
			out := r
			out.RevertToken, out.Applies = back, "at once"
			for _, p := range expanding {
				if p.rule == nil {
					out.Removed = append(slices.Clip(out.Removed), p.id)
				} else {
					out.Saved = append(slices.Clip(out.Saved), p.id)
				}
			}
			return "The owner allowed it.\n" + receiptHooks(out), nil
		},
		Discard: func(ctx context.Context, _ string) { discard(ctx) },
	}
	out, err := h.deps.Approve(ctx, h.card(ctx, call, card, digest, expanding), op)
	if err != nil {
		discard(context.WithoutCancel(ctx))
		return "", fmt.Errorf("the change needs the owner's card, which was not raised: %w", err)
	}
	if len(r.Saved)+len(r.Removed)+len(r.Resumed) > 0 {
		r.Reasons = nil
		return receiptHooks(r) + "\n" + out.Text, nil
	}
	return out.Text, nil
}

// CardLive says the card of a candidate that waits can still be answered: this manager raised it and it is open.
func (h *Hooks) CardLive(card string) bool { return card != "" && h.held(card) }

func (h *Hooks) hold(card string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cards[card] = true
}

func (h *Hooks) release(card string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.cards, card)
}

func (h *Hooks) held(card string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cards[card]
}

type hookRow struct {
	ID       string               `json:"id"`
	Event    hookwire.Event       `json:"event,omitempty"`
	State    string               `json:"activation_state"`
	Paused   string               `json:"paused_by,omitempty"`
	Reason   string               `json:"paused_reason,omitempty"`
	Revision int64                `json:"revision,omitempty"`
	Title    string               `json:"title,omitempty"`
	Mode     hookwire.Mode        `json:"mode,omitempty"`
	Handler  hookwire.HandlerType `json:"handler,omitempty"`
	Off      bool                 `json:"disabled,omitempty"`
	Rule     json.RawMessage      `json:"rule,omitempty"`
	Pending  json.RawMessage      `json:"pending,omitempty"`
}

func (h *Hooks) row(b managerstore.ExtensionBrick) hookRow {
	row := hookRow{ID: b.ID, State: b.State(h.held(b.PendingCardID)), Revision: b.Revision}
	if b.Paused {
		row.Paused, row.Reason = b.PausedBy, b.PausedReason
	}
	text := b.Body
	if text == "" {
		text = b.PendingBody
	}
	if rule, _, err := eval.DecodeRule(json.RawMessage(text)); err == nil {
		row.Event, row.Mode, row.Handler, row.Off = rule.Event, rule.Mode, rule.Handler.Type, rule.Off()
		if rule.Meta != nil {
			row.Title = rule.Meta.Title
		}
	}
	return row
}

// unkept are Persona's own rules that are not stored, each off.
func unkept(bricks map[string]managerstore.ExtensionBrick) []hookwire.RuleConfig {
	return slices.DeleteFunc(eval.Templates(), func(r hookwire.RuleConfig) bool {
		_, kept := bricks[r.ID]
		return kept
	})
}

// offRow is a rule of Persona's own that nobody turned on.
func offRow(rule hookwire.RuleConfig) hookRow {
	return hookRow{ID: rule.ID, Event: rule.Event, State: managerstore.BrickInactive, Handler: rule.Handler.Type, Off: true}
}

func (h *Hooks) list(ctx context.Context) (string, error) {
	_, bricks, err := h.stored(ctx)
	if err != nil {
		return "", err
	}
	rows := []hookRow{}
	for _, id := range slices.Sorted(maps.Keys(bricks)) {
		rows = append(rows, h.row(bricks[id]))
	}
	for _, rule := range unkept(bricks) {
		rows = append(rows, offRow(rule))
	}
	return marshal(map[string]any{"hooks": rows}), nil
}

func (h *Hooks) get(ctx context.Context, id string) (string, error) {
	_, bricks, err := h.stored(ctx)
	if err != nil {
		return "", err
	}
	full := func(b managerstore.ExtensionBrick) hookRow {
		row := h.row(b)
		if b.Body != "" {
			row.Rule = json.RawMessage(b.Body)
		}
		if b.PendingBody != "" {
			row.Pending = json.RawMessage(b.PendingBody)
		}
		return row
	}
	off := func(rule hookwire.RuleConfig) hookRow {
		row := offRow(rule)
		row.Rule = json.RawMessage(body(&rule))
		return row
	}
	if id != "" {
		b, found := bricks[id]
		if !found {
			for _, rule := range unkept(bricks) {
				if rule.ID == id {
					return marshal(off(rule)), nil
				}
			}
			return "", fmt.Errorf("there is no stored rule %q", id)
		}
		return marshal(full(b)), nil
	}
	rows := []hookRow{}
	for _, id := range slices.Sorted(maps.Keys(bricks)) {
		rows = append(rows, full(bricks[id]))
	}
	for _, rule := range unkept(bricks) {
		rows = append(rows, off(rule))
	}
	return marshal(map[string]any{"version": 1, "hooks": rows}), nil
}

func (h *Hooks) path() (string, error) {
	if h.deps.Home == "" {
		return "", errors.New("no Persona home on this manager")
	}
	return filepath.Join(h.deps.Home, HooksFile), nil
}

func (h *Hooks) readFile() (hookDocument, error) {
	path, err := h.path()
	if err != nil {
		return hookDocument{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return hookDocument{}, fmt.Errorf("import: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 256<<10+1))
	if err == nil && len(raw) > 256<<10 {
		err = errors.New(HooksFile + " is too large")
	}
	if err != nil {
		return hookDocument{}, fmt.Errorf("import: %w", err)
	}
	doc, err := readDocument(raw)
	if err != nil {
		return doc, fmt.Errorf("import: %w", err)
	}
	return doc, nil
}

// export writes the approved rules to the file import reads. A different file already there is left alone.
func (h *Hooks) export(ctx context.Context) (string, error) {
	path, err := h.path()
	if err != nil {
		return "", err
	}
	_, bricks, err := h.stored(ctx)
	if err != nil {
		return "", err
	}
	rules := []json.RawMessage{}
	for _, id := range slices.Sorted(maps.Keys(bricks)) {
		if b := bricks[id]; b.Approved() {
			rules = append(rules, json.RawMessage(b.Body))
		}
	}
	doc, err := json.MarshalIndent(hookDocument{Version: 1, Hooks: rules}, "", "  ")
	if err != nil {
		return "", err
	}
	doc = append(doc, '\n')
	old, err := os.ReadFile(path)
	switch {
	case err == nil && !bytes.Equal(old, doc):
		return "A different " + HooksFile + " is there and was left as it is.\n" + string(doc), nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, doc, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return "Wrote " + path + ".\n" + string(doc), nil
}

// revertHooks is the way back from changes: each rule as it was, or its removal, which revert applies again through the
// same checks and cards.
func revertHooks(changes []pendingRule) string {
	var back struct {
		Set    []json.RawMessage `json:"set,omitempty"`
		Remove []string          `json:"remove,omitempty"`
	}
	for _, p := range changes {
		switch {
		case p.same:
		case p.prior != nil:
			back.Set = append(back.Set, json.RawMessage(body(p.prior)))
		case p.rule != nil:
			back.Remove = append(back.Remove, p.id)
		}
	}
	if back.Set == nil && back.Remove == nil {
		return ""
	}
	raw, _ := json.Marshal(back)
	return hookRevert + base64.RawURLEncoding.EncodeToString(packed(raw))
}

func revertedHooks(value json.RawMessage) ([]hookChange, error) {
	bad := errors.New("revert takes a hooks revert_token as value")
	var token string
	if err := json.Unmarshal(value, &token); err != nil || !strings.HasPrefix(token, hookRevert) {
		return nil, bad
	}
	compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, hookRevert))
	if err != nil {
		return nil, bad
	}
	raw, err := unpacked(compressed, 256<<10)
	if err != nil {
		return nil, bad
	}
	var back struct {
		Set    []json.RawMessage `json:"set"`
		Remove []string          `json:"remove"`
	}
	if json.Unmarshal(raw, &back) != nil {
		return nil, bad
	}
	var out []hookChange
	for _, raw := range back.Set {
		out = append(out, hookChange{raw: raw})
	}
	for _, id := range back.Remove {
		out = append(out, hookChange{id: id})
	}
	return out, nil
}

func receiptHooks(r hookReport) string { return "receipt: " + marshal(r) }
