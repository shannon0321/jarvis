package bricks

// persona_settings' lego_bundle changes the owner's MCP sources, tool policy and hooks in one step. A change that only
// narrows is made at once, all of it in one transaction; one that widens stages every part under one card and makes
// them together when the owner allows it, or none of them. This package knows mcp_sources only by its port.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
)

const (
	// BundleKey is persona_settings' key of one change of MCP sources, the tool policy and hooks together.
	BundleKey    = "lego_bundle"
	bundleRevert = "lb1."
	// maxBundleUndo bounds what a bundle's revert_token carries.
	maxBundleUndo = 1 << 20
)

// SourceBundlePort is mcp_sources as a bundle drives it. The manager wires it over assistant/mcpsources, which this
// package never imports.
type SourceBundlePort interface {
	// DryRun is mcp_sources' own preview of action with value: nothing is written.
	DryRun(ctx context.Context, call assistantwire.ToolCall, action string, value json.RawMessage) (json.RawMessage, error)
	// Run is mcp_sources' change, its writes and its card going to ctx's SourceSink, and answers with its report.
	Run(ctx context.Context, call assistantwire.ToolCall, action string, value json.RawMessage) (json.RawMessage, error)
	// Active are the ids of the sources in force.
	Active(context.Context) ([]string, error)
}

// SourceSink takes what a change of mcp_sources would write, and its card, so that a bundle writes them with its own.
type SourceSink struct {
	// Policy is the tool policy the bundle would make, "" for none: the source card names the roles it reaches.
	Policy string
	// Onboard approves a set of source IDs against the proposed policy and hooks.
	Onboard  func([]string) bool
	Planning bool
	// Stage takes the proposed definitions instead of keeping them beside the ones in force.
	Stage func(context.Context, []managerstore.SourceChange) error
	// Commit writes the definitions the change makes active, with the rest of the bundle. card is "" when the change
	// needed none.
	Commit func(ctx context.Context, changes []managerstore.SourceChange, card string) error
	// Card takes the card instead of raising it.
	Card func(context.Context, proto.Interaction, approvalops.Operation) error
}

type sinkKey struct{}

// WithSourceSink has the sources changed under ctx write and ask through sink.
func WithSourceSink(ctx context.Context, sink SourceSink) context.Context {
	return context.WithValue(ctx, sinkKey{}, sink)
}

// SourceSinkFrom is ctx's sink, false when its changes of the sources write themselves.
func SourceSinkFrom(ctx context.Context) (SourceSink, bool) {
	sink, ok := ctx.Value(sinkKey{}).(SourceSink)
	return sink, ok
}

// BundleStore makes a bundle's changes whole (db.DB).
type BundleStore interface {
	StageExtensionBundle(ctx context.Context, changes []managerstore.BundleChange, card string) error
	PromoteExtensionBundle(ctx context.Context, changes []managerstore.BundleChange, card, digest string) error
	DiscardExtensionBundle(ctx context.Context, card string) error
}

// BundleDependencies are what a bundle needs: the policy and the hooks it changes beside the sources' port.
type BundleDependencies struct {
	Store            func() BundleStore // nil: no database
	Policy           *Domain
	Hooks            *Hooks
	Sources          SourceBundlePort
	SourceSelectorID func(selector string) (id, machine string, ok bool)
	// Main: the call is the main conversation's own.
	Main     func(context.Context, assistantwire.ToolCall) bool
	Approve  func(context.Context, proto.Interaction, approvalops.Operation) (approvalops.Outcome, error)
	Language func(context.Context) i18n.Lang
	Now      func() time.Time
	Random   func() string
	Logf     func(string, ...any)
}

// Bundle is persona_settings' lego_bundle.
type Bundle struct{ deps BundleDependencies }

// NewBundle is lego_bundle over deps.
func NewBundle(deps BundleDependencies) *Bundle { return &Bundle{deps: deps} }

// Key and Setting put the bundle in persona_settings' list.
func (b *Bundle) Key() string { return BundleKey }

func (b *Bundle) Setting() assistantwire.Setting {
	return assistantwire.Setting{Key: BundleKey, Title: "Lego bundle", Actions: []string{"describe", "set", "revert"},
		About: "MCP sources, the tool policy and hooks changed together, with one card for what needs the owner",
		Value: `{"mcp_sources"?, "tool_policy"?, "hooks"?} (describe it first)`, DryRun: assistantwire.DryRunSupported}
}

// Owns says whether a revert_token is a bundle's.
func (b *Bundle) Owns(value json.RawMessage) bool {
	var token string
	return json.Unmarshal(value, &token) == nil && strings.HasPrefix(token, bundleRevert)
}

// bundleArgs are persona_settings' arguments as a bundle takes them, paging fields that models send empty included.
type bundleArgs struct {
	Action string          `json:"action"`
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	ID     string          `json:"id"`
	DryRun bool            `json:"dry_run"`
	readview.Window
	Prefix string `json:"prefix"`
}

// Tool is persona_settings for the lego_bundle key, every action.
func (b *Bundle) Tool(ctx context.Context, call assistantwire.ToolCall, raw json.RawMessage) proto.ToolResult {
	var a bundleArgs
	if err := strictValue(raw, &a); err != nil {
		return proto.TextResult("invalid arguments: "+scrubbed(err.Error()), true)
	}
	if a.Key != "" && a.Key != BundleKey {
		return proto.TextResult("that revert_token is lego_bundle's", true)
	}
	if (a.Action == "set" || a.Action == "revert") && !a.DryRun && !b.deps.Main(ctx, call) {
		return proto.TextResult("only the main conversation may change the bundle's settings", true)
	}
	var text string
	var err error
	switch a.Action {
	case "", "list", "get":
		text = "lego_bundle keeps nothing of its own: get tool_policy, hooks or mcp_sources for what is in force."
	case "describe":
		text = prompts.SettingsLegoBundle()
	case "set", "revert":
		var parts bundleParts
		if a.Action == "set" {
			parts, err = readBundle(a.Value)
		} else {
			parts, err = revertedBundle(a.Value)
		}
		if err == nil {
			text, err = b.change(ctx, call, parts, a.DryRun)
		}
	default:
		err = errors.New("lego_bundle takes describe, set and revert")
	}
	if err != nil {
		if res, ok := refused(BundleKey, a.DryRun, err); ok {
			return res
		}
		return proto.TextResult(i18n.English(err), true)
	}
	return proto.TextResult(text, false)
}

// bundleParts are a bundle's parts as they are applied: a set's value, or a revert_token's way back.
type bundleParts struct {
	sourcesAction   string
	sources, policy json.RawMessage
	hooks           []hookChange
	hooksAt         func(int) string
	invocation      *hookInvocation
}

// present says a part was given: a model may send null for one it leaves out.
func present(raw json.RawMessage) bool {
	return len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func readBundle(value json.RawMessage) (bundleParts, error) {
	var v struct {
		Sources    json.RawMessage `json:"mcp_sources"`
		Policy     json.RawMessage `json:"tool_policy"`
		Hooks      json.RawMessage `json:"hooks"`
		Invocation *hookInvocation `json:"invocation"`
	}
	var found faults
	if err := strictValue(value, &v); err != nil {
		found.add("$", err)
		return bundleParts{}, found.err()
	}
	out := bundleParts{sourcesAction: "set", invocation: v.Invocation}
	if present(v.Sources) {
		out.sources = v.Sources
	}
	if present(v.Policy) {
		out.policy = v.Policy
	}
	if present(v.Hooks) {
		doc, err := readDocument(v.Hooks)
		if err != nil {
			found.add("$.hooks", err)
			return bundleParts{}, found.err()
		}
		out.hooks = doc.changes()
		out.hooksAt = func(i int) string { return "$.hooks" + doc.at(i)[1:] }
		if out.invocation == nil {
			out.invocation = doc.Invocation
		}
	}
	if out.sources == nil && out.policy == nil && out.hooks == nil && out.invocation == nil {
		found.put(assistantwire.ValidationIssue{Path: "$", Issue: "names no part", Expected: "mcp_sources, tool_policy or hooks",
			Example: `{"tool_policy":{"version":1,"roles":{}}}`})
	}
	return out, found.err()
}

// bundleUndo is what a bundle's revert_token carries: the way back of each part that changed.
type bundleUndo struct {
	Sources json.RawMessage `json:"mcp_sources,omitempty"` // mcp_sources' revert_token
	Policy  json.RawMessage `json:"tool_policy,omitempty"`
	Hooks   string          `json:"hooks,omitempty"` // hooks' revert_token
}

func (u bundleUndo) token() string {
	if u.Sources == nil && u.Policy == nil && u.Hooks == "" {
		return ""
	}
	raw, _ := json.Marshal(u)
	return bundleRevert + base64.RawURLEncoding.EncodeToString(packed(raw))
}

func revertedBundle(value json.RawMessage) (bundleParts, error) {
	bad := errors.New("revert takes a lego_bundle revert_token as value")
	var token string
	if err := json.Unmarshal(value, &token); err != nil || !strings.HasPrefix(token, bundleRevert) {
		return bundleParts{}, bad
	}
	compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, bundleRevert))
	if err != nil {
		return bundleParts{}, bad
	}
	raw, err := unpacked(compressed, maxBundleUndo)
	var u bundleUndo
	if err != nil || json.Unmarshal(raw, &u) != nil {
		return bundleParts{}, bad
	}
	out := bundleParts{sourcesAction: "revert", sources: u.Sources, policy: u.Policy}
	if u.Hooks != "" {
		quoted, _ := json.Marshal(u.Hooks)
		if out.hooks, err = revertedHooks(quoted); err != nil {
			return bundleParts{}, bad
		}
		out.hooksAt = func(i int) string { return "$.hooks.hooks[" + strconv.Itoa(i) + "]" }
	}
	return out, nil
}

// sourcePlan is what mcp_sources would write, as its own change says.
type sourcePlan struct {
	written, removed []string
	approval         bool
	onboarding       bool
	report           json.RawMessage // a dry run's: mcp_sources' preview
	changes          []managerstore.SourceChange
	card             *proto.Interaction
	op               approvalops.Operation
}

func (p *sourcePlan) add(id string, removed bool) {
	if removed {
		p.removed = append(p.removed, id)
	} else {
		p.written = append(p.written, id)
	}
}

// bundled are the sources' changes as the bundle's, staged when they wait on the card.
func (p sourcePlan) bundled(changes []managerstore.SourceChange) []managerstore.BundleChange {
	out := make([]managerstore.BundleChange, len(changes))
	for i, c := range changes {
		out[i] = managerstore.BundleChange{Kind: managerstore.BrickSource, ID: c.ID, Body: c.Body, Revision: c.Revision, Staged: p.card != nil,
			Catalog: c.Catalog, SealedEnv: c.SealedEnv, SealedHeaders: c.SealedHeaders, OwnerOnboarding: c.OwnerOnboarding}
	}
	return out
}

var errSourceCaptured = errors.New("captured")

// planSources asks mcp_sources what value would change, writing nothing.
func (b *Bundle) planSources(ctx context.Context, call assistantwire.ToolCall, parts bundleParts, plan bundlePlan,
	dryRun bool) (sourcePlan, error) {
	var p sourcePlan
	sink := SourceSink{Policy: policyBody(plan), Planning: true, Onboard: func(ids []string) bool {
		p.onboarding = plan.allowsOnboarding(ids)
		return p.onboarding
	}}
	if dryRun {
		report, err := b.deps.Sources.DryRun(WithSourceSink(ctx, sink), call, parts.sourcesAction, parts.sources)
		if err != nil {
			return p, err
		}
		var preview struct {
			RequiresApproval bool `json:"requires_approval"`
			Changes          []struct {
				ID    string          `json:"id"`
				After json.RawMessage `json:"after"`
			} `json:"changes"`
		}
		if err := json.Unmarshal(report, &preview); err != nil {
			return p, fmt.Errorf("the mcp_sources preview could not be read: %w", err)
		}
		p.report, p.approval = report, preview.RequiresApproval
		for _, c := range preview.Changes {
			p.add(c.ID, !present(c.After))
		}
		return p, nil
	}
	// Stopping the change at its write keeps it from retiring a connection or waking a conversation.
	sink.Stage = func(_ context.Context, changes []managerstore.SourceChange) error { p.changes = changes; return nil }
	sink.Card = func(_ context.Context, ix proto.Interaction, op approvalops.Operation) error {
		p.card, p.op = &ix, op
		return nil
	}
	sink.Commit = func(_ context.Context, changes []managerstore.SourceChange, _ string) error {
		p.changes = changes
		return errSourceCaptured
	}
	if _, err := b.deps.Sources.Run(WithSourceSink(ctx, sink), call, parts.sourcesAction, parts.sources); err != nil && !errors.Is(err, errSourceCaptured) {
		return p, err
	}
	p.approval = p.card != nil
	for _, c := range p.changes {
		p.add(c.ID, c.Body == "")
	}
	return p, nil
}

// bundlePlan is what a bundle would change, weighed and not yet made.
type bundlePlan struct {
	policy  *policyPlan
	hooks   *hookPlan
	sources sourcePlan
}

func (p bundlePlan) policyChanges() bool { return p.policy != nil && !p.policy.unchanged }

func (p bundlePlan) hookRules() []pendingRule {
	if p.hooks == nil {
		return nil
	}
	return slices.Concat(p.hooks.narrowing, p.hooks.expanding)
}

func (p bundlePlan) approval() bool {
	return p.sources.approval || !p.sources.onboarding &&
		(p.policyChanges() && len(p.policy.effects.Reasons) > 0 || p.hooks != nil && len(p.hooks.expanding) > 0)
}

func (p bundlePlan) allowsOnboarding(ids []string) bool {
	if p.hooks != nil && len(p.hooks.expanding) > 0 {
		return false
	}
	for _, rule := range p.hookRules() {
		if rule.rule != nil {
			h := rule.rule.Handler
			if h.Type != hookwire.Declarative || !slices.Contains([]hookwire.Action{hookwire.Pass, hookwire.Deny, hookwire.AskOwner}, h.Action) {
				return false
			}
		}
	}
	if !p.policyChanges() {
		return true
	}
	var before struct{ Roles map[string]json.RawMessage }
	if json.Unmarshal([]byte(p.policy.before), &before) != nil {
		return false
	}
	for _, reason := range p.policy.effects.Reasons {
		if reason.Role != "main" && (p.policy.effects.derived[reason.Role].Base == "" || before.Roles[reason.Role] != nil) {
			return false
		}
		match := func(id string) bool {
			return reason.Why == whyReachesLater && reason.Selector == "allow source:"+id
		}
		if !slices.ContainsFunc(ids, match) {
			return false
		}
	}
	return true
}

func (p bundlePlan) empty() bool {
	return !p.policyChanges() && len(p.hookRules()) == 0 && len(p.sources.written)+len(p.sources.removed) == 0
}

// changes are the policy's and the hooks' of p, waiting on a card when staged.
func (p bundlePlan) changes(staged bool) []managerstore.BundleChange {
	var out []managerstore.BundleChange
	if p.policyChanges() {
		out = append(out, managerstore.BundleChange{Kind: managerstore.BrickPolicy, ID: policyID, Body: p.policy.body, Revision: p.policy.brick.Revision,
			Staged: staged})
	}
	for _, r := range p.hookRules() {
		c := managerstore.BundleChange{Kind: managerstore.BrickHook, ID: r.id, Revision: r.brick.Revision, Remove: r.rule == nil}
		if r.rule != nil {
			c.Body, c.Staged = body(r.rule), staged
		}
		out = append(out, c)
	}
	return out
}

func (p bundlePlan) undo() bundleUndo {
	var u bundleUndo
	if p.policyChanges() {
		u.Policy = json.RawMessage(p.policy.before)
	}
	u.Hooks = revertHooks(p.hookRules())
	return u
}

// plan weighs every part, reports every fault of them at once, and checks them against each other.
func (b *Bundle) plan(ctx context.Context, call assistantwire.ToolCall, parts bundleParts, dryRun bool) (bundlePlan, error) {
	var p bundlePlan
	var found faults
	part := func(path string, err error) {
		if assistantwire.ValidationIssues(err) != nil && path == "$.hooks" {
			path = "$" // the rules' own paths name their place
		}
		found.add(path, err)
	}
	if parts.policy != nil {
		if _, pp, err := b.deps.Policy.plan(ctx, parts.policy); err != nil {
			part("$.tool_policy", err)
		} else {
			p.policy = &pp
		}
	}
	if parts.hooks != nil {
		if hp, err := b.deps.Hooks.plan(ctx, parts.hooks, false, dryRun, parts.hooksAt); err != nil {
			part("$.hooks", err)
		} else {
			p.hooks = &hp
		}
	}
	if parts.sources != nil {
		sources, err := b.planSources(ctx, call, parts, p, dryRun)
		if err != nil {
			part("$.mcp_sources", err)
		} else {
			p.sources = sources
		}
	}
	if err := found.err(); err != nil {
		return p, err
	}
	return p, b.crossCheck(ctx, parts, p)
}

// sourceRef is a source:<id> a document names, at path; key tells it apart from the ones named before.
type sourceRef struct{ path, id, key string }

var policyLists = []string{"allow", "deny", "eager", "lazy", "ask", "allow_exec"}

func (b *Bundle) policyRefs(doc []byte, at string) []sourceRef {
	var p struct {
		Roles map[string]map[string]json.RawMessage `json:"roles"`
	}
	if json.Unmarshal(doc, &p) != nil {
		return nil
	}
	var out []sourceRef
	for role, fields := range p.Roles {
		for _, list := range policyLists {
			var selectors []string
			if json.Unmarshal(fields[list], &selectors) != nil {
				continue
			}
			for i, s := range selectors {
				if id, _, ok := b.deps.SourceSelectorID(s); ok {
					out = append(out, sourceRef{fmt.Sprintf("%s.roles.%s.%s[%d]", at, role, list, i), id, role + " " + list + " " + s})
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b sourceRef) int { return strings.Compare(a.path, b.path) })
	return out
}

func toolNames(names []string, at, key string) []sourceRef {
	var out []sourceRef
	for i, name := range names {
		if id, ok := strings.CutPrefix(name, "source:"); ok {
			out = append(out, sourceRef{fmt.Sprintf("%s[%d]", at, i), id, key + " " + name})
		}
	}
	return out
}

// crossCheck refuses a source:<id> that names no source once the bundle is made: one the bundle names anew, or one it
// removes and still names.
func (b *Bundle) crossCheck(ctx context.Context, parts bundleParts, p bundlePlan) error {
	var refs []sourceRef
	known := map[string]bool{}
	if p.policy != nil {
		for _, r := range b.policyRefs([]byte(p.policy.before), "$.tool_policy") {
			known[r.key] = true
		}
		refs = b.policyRefs(parts.policy, "$.tool_policy")
	}
	if p.hooks != nil {
		for i, c := range parts.hooks {
			if c.rule == nil {
				continue
			}
			at := parts.hooksAt(i) + ".match"
			refs = append(refs, toolNames(c.rule.Match.ToolNames, at+".tool_names", c.id)...)
			for j, any := range c.rule.Match.Any {
				refs = append(refs, toolNames(any.ToolNames, fmt.Sprintf("%s.any[%d].tool_names", at, j), c.id)...)
			}
			if prior := approved(p.hooks.bricks[c.id]); prior != nil {
				for _, r := range toolNames(prior.Match.ToolNames, "", c.id) {
					known[r.key] = true
				}
			}
		}
	}
	if len(refs) == 0 {
		return nil
	}
	active, err := b.deps.Sources.Active(ctx)
	if err != nil {
		return err
	}
	after := slices.DeleteFunc(append(slices.Clone(active), p.sources.written...), func(id string) bool {
		return slices.Contains(p.sources.removed, id)
	})
	var found faults
	for _, r := range refs {
		if !slices.Contains(after, r.id) && (!known[r.key] || slices.Contains(p.sources.removed, r.id)) {
			found.put(assistantwire.ValidationIssue{Path: r.path, Issue: "names a source that is not there once the bundle is made",
				Expected: "the id of a source in force or in the bundle's mcp_sources", Example: `"source:demo"`})
		}
	}
	return found.err()
}

// budgetWarnings are the roles whose up-front declarations would outgrow what Antigravity takes.
func budgetWarnings(e effects) []assistantwire.ValidationIssue {
	var out []assistantwire.ValidationIssue
	for _, r := range e.Roles {
		if d := r.Declared; d != nil && len(d.AgyOverflow) > 0 && d.EagerBytes > d.EagerBytesBefore {
			out = append(out, assistantwire.ValidationIssue{Path: "$.tool_policy.roles." + r.Role + ".eager",
				Issue: fmt.Sprintf("%d up-front tools would wait behind persona_call on Antigravity: %d bytes, over its %d",
					len(d.AgyOverflow), d.AgyBytes, d.AgyLimit),
				Expected: "keep rarely used tools lazy", Example: `"lazy":["tag:read"]`})
		}
	}
	return out
}

type bundlePolicy struct {
	Unchanged bool `json:"unchanged,omitempty"`
	effects
}

type bundleSources struct {
	Changed []string `json:"changed,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// bundleReport is what a bundle, or its dry run, answers with.
type bundleReport struct {
	Key              string                          `json:"key"`
	DryRun           bool                            `json:"dry_run,omitempty"`
	Valid            bool                            `json:"valid,omitempty"`
	Saved            bool                            `json:"saved,omitempty"`
	Unchanged        bool                            `json:"unchanged,omitempty"`
	RequiresApproval *bool                           `json:"requires_approval,omitempty"`
	Sources          json.RawMessage                 `json:"mcp_sources,omitempty"`
	Discovered       json.RawMessage                 `json:"discovered_tools,omitempty"`
	Policy           *bundlePolicy                   `json:"tool_policy,omitempty"`
	Hooks            *hookReport                     `json:"hooks,omitempty"`
	Warnings         []assistantwire.ValidationIssue `json:"warnings,omitempty"`
	Applies          string                          `json:"applies,omitempty"`
	RevertToken      string                          `json:"revert_token,omitempty"`
}

func bundleReceipt(r bundleReport) string {
	r.Key = BundleKey
	return "receipt: " + marshal(r)
}

// made is the receipt of what p made.
func (p bundlePlan) made(revert string) bundleReport {
	out := bundleReport{Saved: true, Applies: "at once; running conversations list their tools again", RevertToken: revert}
	if len(p.sources.written)+len(p.sources.removed) > 0 {
		out.Sources = json.RawMessage(marshal(bundleSources{p.sources.written, p.sources.removed}))
	}
	if p.policyChanges() {
		out.Policy = &bundlePolicy{effects: p.policy.effects}
		out.Warnings = budgetWarnings(p.policy.effects)
	}
	if p.hooks != nil {
		r := hookReport{Key: HooksKey, Resumed: p.hooks.report.Resumed, Withdrawn: p.hooks.report.Withdrawn}
		for _, rule := range p.hookRules() {
			switch {
			case rule.rule == nil:
				r.Removed = append(r.Removed, rule.id)
			case !rule.same:
				r.Saved = append(r.Saved, rule.id)
			}
		}
		if len(r.Saved)+len(r.Removed)+len(r.Resumed)+len(r.Withdrawn) > 0 {
			out.Hooks = &r
		}
	}
	return out
}

func (b *Bundle) change(ctx context.Context, call assistantwire.ToolCall, parts bundleParts, dryRun bool) (string, error) {
	p, err := b.plan(ctx, call, parts, dryRun)
	if err != nil {
		return "", err
	}
	if dryRun {
		return b.preview(parts, p)
	}
	if p.empty() {
		return bundleReceipt(bundleReport{Unchanged: true}), nil
	}
	if p.approval() || approvalops.OwnerRequired(ctx) {
		return b.ask(ctx, call, parts, p)
	}
	made, err := b.make(ctx, call, parts, p, proto.Resolution{}, "", "")
	if errors.Is(err, managerstore.ErrBrickChanged) {
		return "", errors.New("the settings changed meanwhile: get them and set the bundle again")
	}
	if err != nil {
		return "", err
	}
	return bundleReceipt(made), nil
}

// preview is a dry run's answer: what each part would do, whether the owner must allow it, and what a bundle's size costs.
func (b *Bundle) preview(parts bundleParts, p bundlePlan) (string, error) {
	widens := p.approval()
	r := bundleReport{DryRun: true, Valid: true, RequiresApproval: &widens, Sources: p.sources.report}
	if p.policy != nil {
		r.Policy = &bundlePolicy{Unchanged: p.policy.unchanged, effects: p.policy.effects}
		r.Warnings = budgetWarnings(p.policy.effects)
	}
	if p.hooks != nil {
		report := p.hooks.report
		needs := len(p.hooks.expanding) > 0
		report.RequiresApproval = &needs
		if parts.invocation != nil {
			p.hooks.report = report
			if err := b.deps.Hooks.preview(p.hooks, parts.hooks, *parts.invocation); err != nil {
				return "", err
			}
			report = p.hooks.report
		}
		r.Hooks = &report
	}
	return bundleReceipt(r), nil
}

// make writes every change of p in one transaction: the policy's and hooks', and the sources' through mcp_sources' own
// change, which seals, discovers and retires as ever. card is the one the changes waited on, with its digest; r answers
// it. It answers with the revert_token of what it made.
func (b *Bundle) make(ctx context.Context, call assistantwire.ToolCall, parts bundleParts, p bundlePlan, r proto.Resolution,
	card, digest string) (bundleReport, error) {
	st := b.deps.Store()
	if st == nil {
		return bundleReport{}, errors.New("no database on this manager")
	}
	rest := p.changes(card != "")
	undo := p.undo()
	if len(p.sources.written)+len(p.sources.removed) == 0 {
		if err := st.PromoteExtensionBundle(ctx, rest, card, digest); err != nil {
			return bundleReport{}, err
		}
		b.changed(p)
		return p.made(undo.token()), nil
	}
	var committed bool
	var failed error
	changed := func(context.Context, []managerstore.SourceChange) error {
		return errors.New("the MCP sources changed meanwhile")
	}
	sink := SourceSink{Policy: policyBody(p), Stage: changed, Onboard: func(ids []string) bool {
		return p.sources.onboarding && slices.Equal(ids, p.sources.written)
	},
		Card: func(context.Context, proto.Interaction, approvalops.Operation) error {
			return errors.New("the MCP sources changed meanwhile")
		},
		Commit: func(ctx context.Context, changes []managerstore.SourceChange, _ string) error {
			all := slices.Concat(rest, p.sources.bundled(changes))
			// A plan is pinned even when it applies immediately. Replanning may observe a newer source revision.
			if !slices.EqualFunc(changes, p.sources.changes, func(a, b managerstore.SourceChange) bool {
				return a.ID == b.ID && a.Body == b.Body && a.Revision == b.Revision
			}) {
				failed = managerstore.ErrBrickChanged
			} else {
				failed = st.PromoteExtensionBundle(ctx, all, card, digest)
			}
			committed = failed == nil
			return failed
		},
	}
	var report string
	var err error
	if p.sources.card != nil {
		report, err = p.sources.op.Apply(WithSourceSink(ctx, sink), r)
	} else {
		var raw json.RawMessage
		raw, err = b.deps.Sources.Run(WithSourceSink(ctx, sink), call, parts.sourcesAction, parts.sources)
		report = string(raw)
	}
	switch {
	case errors.Is(failed, managerstore.ErrBrickChanged):
		return bundleReport{}, managerstore.ErrBrickChanged
	case err != nil:
		return bundleReport{}, err
	case !committed:
		return bundleReport{}, managerstore.ErrBrickChanged // the sources no longer differ: what the bundle was made against is gone
	}
	var made struct {
		Revert     json.RawMessage `json:"revert_token"`
		Discovered json.RawMessage `json:"discovered_tools"`
	}
	if json.Unmarshal([]byte(report), &made) == nil {
		undo.Sources = made.Revert
	}
	b.changed(p)
	out := p.made(undo.token())
	out.Discovered = made.Discovered
	return out, nil
}

func policyBody(p bundlePlan) string {
	if p.policy == nil {
		return ""
	}
	return p.policy.body
}

// changed tells what the policy and the hooks changed; mcp_sources tells of its own.
func (b *Bundle) changed(p bundlePlan) {
	if p.policyChanges() {
		b.deps.Policy.deps.Changed()
	}
	if len(p.hookRules()) > 0 {
		b.deps.Hooks.moved()
	}
}

// ask stages every part of p under one card and raises it: allowed, all of them are made together; declined or left
// unanswered, none is, and nothing staged stays.
func (b *Bundle) ask(ctx context.Context, call assistantwire.ToolCall, parts bundleParts, p bundlePlan) (string, error) {
	st := b.deps.Store()
	if st == nil {
		return "", errors.New("no database on this manager")
	}
	card := "ix_" + b.deps.Random()
	if p.sources.card != nil {
		card = p.sources.card.ID
	}
	// Sources that need no card of their own are not staged: the digest pins them, and they are written with the rest.
	all := slices.Concat(p.changes(true), p.sources.bundled(p.sources.changes))
	digest := managerstore.BundleDigest(all)
	b.deps.Policy.hold(card)
	b.deps.Hooks.hold(card)
	release := func() {
		b.deps.Policy.release(card)
		b.deps.Hooks.release(card)
	}
	discard := func(ctx context.Context) {
		release()
		if err := st.DiscardExtensionBundle(ctx, card); err != nil {
			b.deps.Logf("lego_bundle: drop the changes of card %s: %v", card, err)
		}
	}
	if err := st.StageExtensionBundle(ctx, all, card); err != nil {
		discard(context.WithoutCancel(ctx))
		if errors.Is(err, managerstore.ErrBrickChanged) {
			return "", errors.New("the settings changed meanwhile: get them and set the bundle again")
		}
		return "", err
	}
	op := approvalops.Operation{NativeOnly: true, Replacement: BundleKey,
		Denied:     "The owner declined: nothing of the bundle changed.",
		Unanswered: "The owner did not answer: nothing of the bundle changed.",
		Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
			if !r.UserAllowed() {
				return "", approvalops.ErrStale
			}
			made, err := b.make(ctx, call, parts, p, r, card, digest)
			if errors.Is(err, managerstore.ErrBrickChanged) {
				return "", fmt.Errorf("%w: the settings changed after this card was made", approvalops.ErrStale)
			}
			if err != nil {
				return "", err
			}
			release()
			return "The owner allowed it.\n" + bundleReceipt(made), nil
		},
		Discard: func(ctx context.Context, _ string) { discard(ctx) },
	}
	out, err := b.deps.Approve(ctx, b.card(ctx, call, card, digest, p), op)
	if err != nil {
		discard(context.WithoutCancel(ctx))
		return "", fmt.Errorf("the bundle needs the owner's card, which was not raised: %w", err)
	}
	return out.Text, nil
}

// card is the bundle's one approval card: the sources as mcp_sources words them, then the policy's and the hooks' own
// lines, pinned to one digest. A card with secrets to enter is mcp_sources' own, which takes them.
func (b *Bundle) card(ctx context.Context, call assistantwire.ToolCall, id, digest string, p bundlePlan) proto.Interaction {
	l := b.deps.Language(ctx)
	t := func(key string, args i18n.Args) string { return i18n.T(l, "assistant-tool_policy."+key, args) }
	ix := proto.Interaction{Kind: proto.IxPermission, ToolName: "persona_settings", SessionTitle: "Persona"}
	input := map[string]any{"setting": BundleKey, "action": "set", "digest": digest}
	var lines []string
	switch {
	case p.sources.card != nil:
		ix = *p.sources.card
		lines = append(lines, t("bundle_sources", nil), ix.Summary)
		input["mcp_sources"] = ix.ToolInput
	case len(p.sources.written)+len(p.sources.removed) > 0:
		lines = append(lines, t("bundle_sources", nil))
		for _, source := range p.sources.written {
			lines = append(lines, t("bundle_source_changed", i18n.Args{"id": source}))
		}
		for _, source := range p.sources.removed {
			lines = append(lines, t("bundle_source_removed", i18n.Args{"id": source}))
		}
		input["mcp_sources"] = bundleSources{p.sources.written, p.sources.removed}
	}
	if p.policyChanges() {
		lines = append(lines, b.deps.Policy.lines(ctx, p.policy.effects)...)
		input["tool_policy"] = json.RawMessage(p.policy.body)
	}
	if rules := p.hookRules(); len(rules) > 0 {
		// The hooks' own card, without its digest line: the bundle's digest covers the rules.
		own := b.deps.Hooks.card(ctx, call, id, digest, rules)
		said := strings.Split(own.Summary, "\n")
		lines = append(lines, said[:len(said)-1]...)
		var shown struct {
			Rules []any `json:"rules"`
		}
		if json.Unmarshal(own.ToolInput, &shown) == nil {
			input["hooks"] = shown.Rules
		}
	}
	lines = append(lines, t("bundle_digest", i18n.Args{"digest": fmt.Sprintf("%.12s", digest)}))
	now := b.deps.Now().UTC()
	ix.ID, ix.MachineID, ix.SessionID = id, call.MachineID, call.SessionID
	ix.ToolTitle, ix.Summary = t("bundle_title", nil), strings.Join(lines, "\n")
	ix.ToolInput, ix.CreatedAt, ix.ExpiresAt = json.RawMessage(marshal(input)), now, now.Add(cardWait)
	return ix
}

// strictValue decodes one JSON value into v, refusing fields v does not have.
func strictValue(raw json.RawMessage, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}
