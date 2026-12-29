// Package bricks is persona_settings' tool_policy and hooks: the owner's policy of which tools each kind of
// conversation gets, and their lifecycle hooks, kept as extension bricks. A change is weighed before it is saved: one
// that only narrows is saved at once with a way back; one that widens waits on the owner's card, pinned to its digest,
// while what is in force stays. A call the policy holds waits on the owner's card too.
package bricks

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Key is persona_settings' key of the owner's tool policy.
const Key = "tool_policy"

const (
	// policyID names the one brick of the policy: its whole document.
	policyID = "roles"
	// File is where export writes the policy and import reads it, in Persona's home on the manager.
	File = "roles.json"
	// noPolicy is the document that restricts nothing.
	noPolicy = `{"version":1,"roles":{}}`
	// cardWait is how long a card waits for the owner before it expires.
	cardWait     = 15 * time.Minute
	revertPrefix = "tp1."
)

// ErrUnread is InForce's error when the store could not say what is in force.
var ErrUnread = errors.New("tool_policy not read")

// View is what one kind of conversation, or one of the owner's derived roles, gets under a policy, as discovery lists it.
type View struct {
	Role string
	// Base and Title are a derived role's: the built-in kind it varies and its name for people.
	Base, Title          string
	Tools                []Tool
	EagerBytes, AgyBytes int      // what the up-front declarations and persona_call weigh, as sent and as Antigravity takes them
	Overflow             []string // up-front tools Antigravity would keep behind persona_call
}

// Tool is one tool of a view.
type Tool struct {
	Name        string
	Eager, Asks bool
}

// Selector is a selector of a policy, where it stands.
type Selector struct{ Role, List, Selector string }

// Text is a standing rule or instruction a conversation of a role is given.
type Text struct{ Source, Body string }

// Policy reads policy documents; the manager's compiler implements it.
type Policy interface {
	// Check decodes a document strictly and returns it as it is kept.
	Check(raw json.RawMessage) (string, error)
	// Current is the document in force, "" for none.
	Current(context.Context) string
	// Views lists what every kind of conversation gets under body ("": no policy).
	Views(ctx context.Context, body string) ([]View, error)
	// Known says whether there is a tool of that name now.
	Known(context.Context) func(string) bool
	// Later are after's selectors that could give a tool added later more than before did.
	Later(before, after string, known func(string) bool) ([]Selector, error)
	// Notes are after's selectors that move nothing: a floor tool's, and names no tool has.
	Notes(after string, known func(string) bool) (floor, unknown []Selector, err error)
}

// Store keeps the bricks (db.DB).
type Store interface {
	ExtensionBrick(ctx context.Context, kind, id string) (managerstore.ExtensionBrick, bool, error)
	CommitExtensionBrick(ctx context.Context, kind, id, body string, revision int64) (managerstore.ExtensionBrick, error)
	StageExtensionBrick(ctx context.Context, kind, id, body, cardID string, revision int64) (managerstore.ExtensionBrick, error)
	PromoteExtensionBrick(ctx context.Context, kind, id, cardID, digest string, revision int64) (managerstore.ExtensionBrick, error)
	DiscardExtensionBrick(ctx context.Context, kind, id, cardID string) error
}

// Dependencies are what the domain needs of the manager.
type Dependencies struct {
	Store  func() Store // nil: no database
	Policy Policy
	// Main: the call is the main conversation's own.
	Main func(context.Context, assistantwire.ToolCall) bool
	// Approve shows a change's card and applies the operation on the owner's answer.
	Approve func(context.Context, proto.Interaction, approvalops.Operation) (approvalops.Outcome, error)
	// Wait shows a call's card and waits for the answer.
	Wait func(context.Context, proto.Interaction) (proto.Resolution, error)
	// Changed tells running conversations their tool lists changed.
	Changed  func()
	Standing func(ctx context.Context, role string) []Text
	Language func(context.Context) i18n.Lang
	Home     string
	Now      func() time.Time
	Random   func() string
	Logf     func(string, ...any)
}

// Domain is persona_settings' tool_policy.
type Domain struct {
	deps  Dependencies
	mu    sync.Mutex
	cards map[string]bool // the cards this process raised and can still apply
}

func New(deps Dependencies) *Domain { return &Domain{deps: deps, cards: map[string]bool{}} }

// Key and Setting put the policy in persona_settings' list.
func (d *Domain) Key() string { return Key }

func (d *Domain) Setting() assistantwire.Setting {
	return assistantwire.Setting{Key: Key, Title: "Tool policy", Actions: []string{"get", "set", "revert", "import", "export"},
		About: "which tools each kind of conversation gets, declares up front and asks the owner before running",
		Value: "the whole policy document (describe it first)", DryRun: assistantwire.DryRunSupported}
}

// Owns says whether a revert_token is one of the policy's.
func (d *Domain) Owns(value json.RawMessage) bool {
	var token string
	return json.Unmarshal(value, &token) == nil && strings.HasPrefix(token, revertPrefix)
}

// Tool is persona_settings for the tool_policy key, every action.
func (d *Domain) Tool(ctx context.Context, call assistantwire.ToolCall, raw json.RawMessage) proto.ToolResult {
	var a struct {
		Action string          `json:"action"`
		Key    string          `json:"key"`
		Value  json.RawMessage `json:"value"`
		DryRun bool            `json:"dry_run"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return proto.TextResult(fmt.Sprintf("invalid arguments: %v", err), true)
	}
	if a.Key != "" && a.Key != Key {
		return proto.TextResult("that revert_token is tool_policy's", true)
	}
	writes := a.Action == "set" || a.Action == "revert" || a.Action == "import"
	if (writes && !a.DryRun || a.Action == "export") && !d.deps.Main(ctx, call) {
		return proto.TextResult("only the main conversation may change the tool policy or export it", true)
	}
	var text string
	var err error
	switch a.Action {
	case "", "list":
		text, err = d.list(ctx)
	case "describe":
		text = prompts.SettingsToolPolicy()
	case "get":
		text, err = d.get(ctx)
	case "set":
		text, err = d.change(ctx, call, a.Value, a.DryRun)
	case "revert":
		var body json.RawMessage
		if body, err = revertBody(a.Value); err == nil {
			text, err = d.change(ctx, call, body, a.DryRun)
		}
	case "import":
		var body json.RawMessage
		if body, err = d.read(); err == nil {
			text, err = d.change(ctx, call, body, a.DryRun)
		}
	case "export":
		text, err = d.export(ctx)
	default:
		err = errors.New("tool_policy takes list, describe, get, set, revert, import and export")
	}
	if err != nil {
		if res, ok := refused(Key, a.DryRun, err); ok {
			return res
		}
		return proto.TextResult(i18n.English(err), true)
	}
	return proto.TextResult(text, false)
}

func (d *Domain) store() (Store, error) {
	if st := d.deps.Store(); st != nil {
		return st, nil
	}
	return nil, errors.New("no database on this manager")
}

func (d *Domain) brick(ctx context.Context) (Store, managerstore.ExtensionBrick, bool, error) {
	st, err := d.store()
	if err != nil {
		return nil, managerstore.ExtensionBrick{}, false, err
	}
	b, found, err := st.ExtensionBrick(ctx, managerstore.BrickPolicy, policyID)
	return st, b, found, err
}

// InForce is the stored policy in force for the compiler: body "" for none; an error when the store cannot say, or
// keeps one that was not approved (the compiler then keeps the last good one).
func (d *Domain) InForce(ctx context.Context) (body, digest string, revision int64, err error) {
	if d.deps.Store() == nil {
		return "", "", 0, nil
	}
	_, b, found, err := d.brick(ctx)
	switch {
	case err != nil:
		return "", "", 0, fmt.Errorf("%w: %w", ErrUnread, err)
	case !found || b.Body == "" || b.Paused:
		return "", "", b.Revision, nil
	case !b.Approved():
		return "", "", b.Revision, errors.New("tool_policy: the stored policy is not the approved one")
	}
	return b.Body, b.ApprovedDigest, b.Revision, nil
}

type state struct {
	State    string          `json:"activation_state"`
	Paused   bool            `json:"paused,omitempty"` // apart from the state: in force neither way
	Revision int64           `json:"revision,omitempty"`
	Digest   string          `json:"digest,omitempty"`
	Policy   json.RawMessage `json:"policy,omitempty"`
	Pending  *pending        `json:"pending,omitempty"`
	Error    string          `json:"error,omitempty"`
	// InForce is what applies when it is not the stored policy.
	InForce json.RawMessage `json:"in_force,omitempty"`
}

type pending struct {
	Digest string          `json:"digest"`
	Policy json.RawMessage `json:"policy"`
}

func (d *Domain) state(ctx context.Context) (state, error) {
	_, b, _, err := d.brick(ctx)
	if err != nil {
		return state{}, err
	}
	s := state{State: b.State(d.held(b.PendingCardID)), Paused: b.Paused, Revision: b.Revision}
	if b.Body != "" {
		s.Digest, s.Policy = b.Digest, json.RawMessage(b.Body)
		if _, err := d.deps.Policy.Check(s.Policy); err != nil {
			s.Error = err.Error()
		} else if !b.Approved() {
			s.Error = "the stored policy is not the approved one"
		}
		if current := d.deps.Policy.Current(ctx); current != "" && current != b.Body {
			s.InForce = json.RawMessage(current)
		}
	}
	if b.PendingDigest != "" {
		s.Pending = &pending{Digest: b.PendingDigest, Policy: json.RawMessage(b.PendingBody)}
	}
	return s, nil
}

func (d *Domain) list(ctx context.Context) (string, error) {
	s, err := d.state(ctx)
	if err != nil {
		return "", err
	}
	s.Policy, s.Pending, s.InForce = nil, nil, nil
	return marshal(s), nil
}

func (d *Domain) get(ctx context.Context) (string, error) {
	s, err := d.state(ctx)
	if err != nil {
		return "", err
	}
	return marshal(s), nil
}

// base is the document a change is weighed against: the approved one, in force or paused (a resume brings it back),
// else what is in force.
func (d *Domain) base(ctx context.Context, b managerstore.ExtensionBrick) string {
	if b.Approved() {
		if kept, err := d.deps.Policy.Check(json.RawMessage(b.Body)); err == nil {
			return kept
		}
	}
	if body := d.deps.Policy.Current(ctx); body != "" {
		return body
	}
	return noPolicy
}

// policyPlan is a change of the policy, weighed and not yet made.
type policyPlan struct {
	body, before string
	brick        managerstore.ExtensionBrick
	// unchanged: the document is what is in force, and the stored row is that.
	unchanged bool
	effects   effects
}

// plan weighs the document raw against the one in force, writing nothing.
func (d *Domain) plan(ctx context.Context, raw json.RawMessage) (Store, policyPlan, error) {
	body, err := d.deps.Policy.Check(raw)
	if err != nil {
		return nil, policyPlan{}, err
	}
	if len(body) > managerstore.MaxBrickBody {
		return nil, policyPlan{}, managerstore.ErrBrickTooLarge // a dry run says so too
	}
	st, brick, _, err := d.brick(ctx)
	if err != nil {
		return nil, policyPlan{}, err
	}
	p := policyPlan{body: body, before: d.base(ctx, brick), brick: brick}
	if p.unchanged = body == p.before && (brick.Body == "" || brick.Approved()); p.unchanged {
		return st, p, nil
	}
	p.effects, err = d.weigh(ctx, p.before, body)
	return st, p, err
}

// change saves the document raw, or with dryRun only says what saving it would do.
func (d *Domain) change(ctx context.Context, call assistantwire.ToolCall, raw json.RawMessage, dryRun bool) (string, error) {
	st, p, err := d.plan(ctx, raw)
	if err != nil {
		return "", err
	}
	body, before, brick, effects := p.body, p.before, p.brick, p.effects
	// Setting what is in force changes nothing, unless the stored row is not that: then it is saved again.
	if p.unchanged {
		if brick.PendingDigest == "" || dryRun || approvalops.OwnerRequired(ctx) {
			return receipt(report{Unchanged: true, DryRun: dryRun}), nil
		}
		// Setting what is in force withdraws the change that waits.
		if err := st.DiscardExtensionBrick(ctx, managerstore.BrickPolicy, policyID, ""); err != nil {
			return "", err
		}
		return receipt(report{Unchanged: true, Withdrawn: brick.PendingDigest}), nil
	}
	if dryRun {
		widens := len(effects.Reasons) > 0
		return receipt(report{DryRun: true, RequiresApproval: &widens, effects: effects}), nil
	}
	if len(effects.Reasons) == 0 && !approvalops.OwnerRequired(ctx) {
		saved, err := st.CommitExtensionBrick(ctx, managerstore.BrickPolicy, policyID, body, brick.Revision)
		if errors.Is(err, managerstore.ErrBrickChanged) {
			return "", errors.New("the policy changed meanwhile: get it and set it again")
		}
		if err != nil {
			return "", err
		}
		d.deps.Changed()
		return receipt(d.saved(saved, before, effects)), nil
	}
	return d.ask(ctx, call, st, brick, before, body, effects)
}

func (d *Domain) saved(b managerstore.ExtensionBrick, before string, effects effects) report {
	return report{Saved: true, Revision: b.Revision, Digest: b.Digest, Applies: "at once; running conversations list their tools again",
		RevertToken: revertToken(before), effects: effects}
}

// ask keeps body beside the policy in force and raises its card: the change takes effect only when the owner allows
// that very document over the policy it was compared with.
func (d *Domain) ask(ctx context.Context, call assistantwire.ToolCall, st Store, brick managerstore.ExtensionBrick, before, body string, effects effects) (string, error) {
	digest := managerstore.BrickDigest(body)
	if brick.PendingDigest == digest && d.held(brick.PendingCardID) {
		return "This very change already waits on the owner's card.", nil
	}
	card := "ix_" + d.deps.Random()
	d.hold(card)
	if _, err := st.StageExtensionBrick(ctx, managerstore.BrickPolicy, policyID, body, card, brick.Revision); err != nil {
		d.release(card)
		if errors.Is(err, managerstore.ErrBrickChanged) {
			return "", errors.New("the policy changed meanwhile: get it and set it again")
		}
		return "", err
	}
	discard := func(ctx context.Context) {
		d.release(card)
		if err := st.DiscardExtensionBrick(ctx, managerstore.BrickPolicy, policyID, card); err != nil {
			d.deps.Logf("tool_policy: drop the change of card %s: %v", card, err)
		}
	}
	op := approvalops.Operation{NativeOnly: true, Replacement: Key,
		Denied:     "The owner declined: the tool policy is unchanged.",
		Unanswered: "The owner did not answer: the tool policy is unchanged.",
		Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
			if !r.UserAllowed() {
				return "", approvalops.ErrStale
			}
			saved, err := st.PromoteExtensionBrick(ctx, managerstore.BrickPolicy, policyID, card, digest, brick.Revision)
			if errors.Is(err, managerstore.ErrBrickChanged) {
				return "", fmt.Errorf("%w: the policy changed after this card was made", approvalops.ErrStale)
			}
			if err != nil {
				return "", err
			}
			d.deps.Changed()
			return "The owner allowed it.\n" + receipt(d.saved(saved, before, effects)), nil
		},
		Discard: func(ctx context.Context, _ string) { discard(ctx) },
	}
	out, err := d.deps.Approve(ctx, d.card(ctx, call, card, digest, effects), op)
	if err != nil {
		discard(context.WithoutCancel(ctx))
		return "", fmt.Errorf("the change needs the owner's card, which was not raised: %w", err)
	}
	return out.Text, nil
}

func (d *Domain) hold(card string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cards[card] = true
}

func (d *Domain) release(card string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.cards, card)
}

func (d *Domain) held(card string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cards[card]
}

// Confirm asks the owner before a call their policy holds; nil only when they allowed it.
func (d *Domain) Confirm(ctx context.Context, call assistantwire.ToolCall, name string, args json.RawMessage) error {
	now := d.deps.Now().UTC()
	ix := proto.Interaction{ID: "ix_" + d.deps.Random(), MachineID: call.MachineID, SessionID: call.SessionID,
		Kind: proto.IxPermission, ToolName: name, SessionTitle: "Persona", CreatedAt: now, ExpiresAt: now.Add(cardWait),
		Summary: i18n.T(d.deps.Language(ctx), "assistant-tool_policy.ask", i18n.Args{"tool": name}),
		// Only the owner answers what their own rule holds, never the main conversation for them.
		HookRoute: string(hookwire.AskOwner)}
	if json.Valid(args) && bytes.HasPrefix(bytes.TrimSpace(args), []byte("{")) {
		ix.ToolInput = args
	}
	r, err := d.deps.Wait(ctx, ix)
	if err != nil {
		return fmt.Errorf("the owner could not be asked about %s: %w", name, err)
	}
	if !r.UserAllowed() {
		return fmt.Errorf("the owner did not allow %s, which their tool policy asks about first: nothing ran", name)
	}
	return nil
}

func (d *Domain) path() (string, error) {
	if d.deps.Home == "" {
		return "", errors.New("no Persona home on this manager")
	}
	return filepath.Join(d.deps.Home, File), nil
}

func (d *Domain) read() (json.RawMessage, error) {
	path, err := d.path()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("import: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, managerstore.MaxBrickBody+1))
	if err == nil && len(raw) > managerstore.MaxBrickBody {
		err = managerstore.ErrBrickTooLarge
	}
	if err != nil {
		return nil, fmt.Errorf("import: %w", err)
	}
	return raw, nil
}

// export writes the approved policy to the file import reads. A different file already there is left alone.
func (d *Domain) export(ctx context.Context) (string, error) {
	path, err := d.path()
	if err != nil {
		return "", err
	}
	_, brick, _, err := d.brick(ctx)
	if err != nil {
		return "", err
	}
	body := d.base(ctx, brick)
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, []byte(body), "", "  "); err != nil {
		return "", err
	}
	pretty.WriteByte('\n')
	out := struct {
		Path    string          `json:"path"`
		Written bool            `json:"written"`
		Policy  json.RawMessage `json:"policy"`
	}{Path: path, Policy: json.RawMessage(body)}
	old, err := os.ReadFile(path)
	switch {
	case err == nil && !bytes.Equal(old, pretty.Bytes()):
		return "A different " + File + " is there and was left as it is.\n" + marshal(out), nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, pretty.Bytes(), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	out.Written = true
	return marshal(out), nil
}

// revertToken is the way back to before: the document itself, compressed, which revert saves again through the same
// checks and cards.
func revertToken(before string) string {
	return revertPrefix + base64.RawURLEncoding.EncodeToString(packed([]byte(before)))
}

// packed is what a revert_token carries.
func packed(data []byte) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_, _ = z.Write(data) // to memory
	_ = z.Close()
	return b.Bytes()
}

// unpacked reads at most most bytes of what a revert_token carries.
func unpacked(data []byte, most int64) ([]byte, error) {
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(z, most+1))
	if err == nil && int64(len(out)) > most {
		err = managerstore.ErrBrickTooLarge
	}
	return out, err
}

func revertBody(value json.RawMessage) (json.RawMessage, error) {
	bad := errors.New("revert takes a tool_policy revert_token as value")
	var token string
	if err := json.Unmarshal(value, &token); err != nil || !strings.HasPrefix(token, revertPrefix) {
		return nil, bad
	}
	compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, revertPrefix))
	if err != nil {
		return nil, bad
	}
	body, err := unpacked(compressed, managerstore.MaxBrickBody)
	if err != nil {
		return nil, bad
	}
	return body, nil
}

func marshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

// CardLive says the card of a candidate that waits can still be answered: this manager raised it and it is open.
func (d *Domain) CardLive(card string) bool { return card != "" && d.held(card) }
