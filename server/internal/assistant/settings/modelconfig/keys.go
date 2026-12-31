package modelconfig

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	keyPrefix = "models."
	// bypass is the permission mode that skips every prompt: setting it waits for the owner's card.
	bypass = "bypassPermissions"
	// cardWait is how long the owner's card waits before it expires and changes nothing.
	cardWait = 15 * time.Minute
)

func (u Use) key() string { return keyPrefix + u.ID }

// self: the main conversation runs on this use, so a change can lock it out.
func (u Use) self() bool { return u.ID == "assistant" || u.ID == "assistant.main" }

// applies is when a change of the use takes effect.
func (u Use) applies() string {
	switch {
	case !u.Own:
		return "never from here: it follows " + keyPrefix + u.Parent
	case u.ID == "assistant":
		return "for new conversations and scheduled tasks from their next start, and for the main conversation from its next message while models.assistant.main inherits"
	case u.ID == "assistant.main":
		return "from the main conversation's next message"
	case u.ID == "agent.new":
		return "for Agents started from now on (Lark /agent too while models.lark.agent inherits); running Agents keep theirs"
	case u.ID == "lark.agent":
		return "for Agents started with /agent in Lark from now on"
	case u.ID == "kb":
		return "from the next background request (reply drafts, main chat handoff, extension calls)"
	}
	return ""
}

// Entries are the model configuration's persona_settings keys: model_config.kb as it always was, and models.<id> for
// every built-in use.
func (d *Domain) Entries() []settings.Entry {
	var out []settings.Entry
	for _, u := range d.deps.Uses {
		if u.ID == "kb" {
			out = append(out, d.legacyEntry(u))
		}
		out = append(out, d.entry(u))
	}
	return out
}

func (d *Domain) entry(u Use) settings.Entry {
	actions, value := []string{"get", "set", "test"}, "an object of only the fields to change (see Schema); test: a provider ID from get's provider_ids"
	if !u.Own {
		actions, value = []string{"get", "test"}, "test: a provider ID from get's provider_ids"
	}
	meta := settings.Meta{Risk: settings.RiskNormal, Applies: u.applies(), Schema: u.schema()}
	if u.self() {
		meta.Risk, meta.Preflight = settings.RiskSelf, "a live probe of the launcher on the main chat's computer"
	}
	if u.Own {
		meta.Raw = func(ctx context.Context) (json.RawMessage, error) { return d.raw(ctx, u) }
	}
	parent := ""
	if u.Parent != "" {
		parent = keyPrefix + u.Parent
	}
	about := prompts.RenderModelUseSetting(prompts.ModelUseSetting{Name: d.deps.Name(i18n.En, u.ID), Parent: parent,
		ReadOnly: !u.Own, Launcher: u.Kind == "launcher", ConfigDir: u.ConfigDirs})
	entry := settings.Entry{
		Setting:         assistantwire.Setting{Key: u.key(), Title: d.deps.Name(i18n.En, u.ID), Actions: actions, About: about, Value: value},
		Get:             func(ctx context.Context) (string, error) { return d.get(ctx, u, false) },
		DescribeCurrent: func(ctx context.Context) (string, error) { return d.get(ctx, u, true) },
		Title:           func(l i18n.Lang) string { return d.deps.Name(l, u.ID) },
		Meta:            meta,
		Prepare: func(ctx context.Context, action string, raw json.RawMessage) (*settings.Change, error) {
			switch action {
			case "set":
				return d.set(ctx, u, raw)
			case "test":
				return d.test(ctx, u.key(), u.ID, raw, "provider_ids")
			}
			return nil, fmt.Errorf("%s does not take %q (it takes %s)", u.key(), action, strings.Join(actions, ", "))
		},
	}
	if u.ContextPolicy {
		entry.Details = func(ctx context.Context) any { return d.deps.ContextReport(ctx, u.ID) }
	}
	return entry
}

// schema is the JSON Schema of what set takes (of a use without a binding of its own: what test takes).
func (u Use) schema() json.RawMessage {
	if !u.Own {
		return json.RawMessage(`{"type":"string"}`)
	}
	text := map[string]any{"type": []string{"string", "null"}}
	props := map[string]any{"provider": text, "model": text, "effort": text, "runtime": map[string]any{"type": "string"},
		"inherit": map[string]any{"const": true}, "revision": map[string]any{"type": "integer", "minimum": 0}}
	if u.Kind == "launcher" {
		props["speed"] = map[string]any{"enum": []any{nil, "standard", "fast", "ultrafast"}}
		modes := []any{nil}
		for _, m := range proto.PermissionModes {
			modes = append(modes, m)
		}
		props["permission_mode"] = map[string]any{"enum": modes}
	}
	if u.ContextPolicy {
		props["context_policy"] = map[string]any{
			"type": []string{"object", "null"},
			"properties": map[string]any{
				"context_window_tokens": map[string]any{"type": "integer", "minimum": 1},
				"auto_compact_tokens":   map[string]any{"type": "integer", "minimum": 1},
			},
		}
	}
	if u.ConfigDirs {
		props["config_dir"] = map[string]any{"enum": []any{ConfigDirPrivate, ConfigDirLegacy, nil}}
	}
	raw, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "additionalProperties": false, "minProperties": 1})
	return raw
}

// view is what get returns: the binding in effect first, so a receipt's clipped before and after show it.
type view struct {
	Key       string  `json:"key"`
	Effective Binding `json:"effective"`
	// Inherits: the use has no provider of its own and runs on what it follows.
	Inherits      bool     `json:"inherits"`
	Follows       string   `json:"follows,omitempty"`
	InheritedFrom string   `json:"inherited_from,omitempty"`
	Revision      int64    `json:"revision"`
	Override      Binding  `json:"override"`
	ReadOnly      bool     `json:"read_only,omitempty"`
	Fields        []string `json:"fields"`
	Status        string   `json:"status,omitempty"`
	ProviderIDs   []string `json:"provider_ids"`
	Providers     any      `json:"providers,omitempty"`
}

func (d *Domain) get(ctx context.Context, u Use, includeProviders bool) (string, error) {
	p, err := d.deps.Read(ctx, u.ID)
	if err != nil {
		return "", err
	}
	f := p.Facts()
	v := view{Key: u.key(), Effective: f.Effective, Inherits: !u.Own || f.Override.Provider == "", InheritedFrom: f.InheritedFrom,
		Revision: f.Revision, Override: f.Override, ReadOnly: !u.Own, Fields: f.Fields, Status: f.Status, ProviderIDs: f.ProviderIDs}
	if includeProviders {
		_, v.Providers = p.View(ctx)
	}
	if u.Parent != "" {
		v.Follows = keyPrefix + u.Parent
	}
	raw, err := json.Marshal(v)
	return string(raw), err
}

// raw is the use's own binding as set takes it back.
func (d *Domain) raw(ctx context.Context, u Use) (json.RawMessage, error) {
	p, err := d.deps.Read(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	return u.value(p.Facts().Override)
}

// value is a binding of the use as set takes it: every field the use has, null for an empty one, so that setting it
// again restores exactly that binding.
func (u Use) value(b Binding) (json.RawMessage, error) {
	orNull := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	v := map[string]any{"provider": orNull(b.Provider), "model": orNull(b.Model), "effort": orNull(b.Effort)}
	if u.Kind == "launcher" {
		v["speed"] = orNull(b.Speed)
		v["permission_mode"] = orNull(b.PermissionMode)
	}
	if u.ContextPolicy {
		v["context_policy"] = b.ContextPolicy
	}
	if u.ConfigDirs {
		v["config_dir"] = cmp.Or(b.ConfigDir, ConfigDirPrivate)
	}
	return json.Marshal(v)
}

// setValue is what set takes: the fields of Settings › Model configuration's save a person may change, inherit, and
// the revision get returned.
type setValue struct {
	Provider       json.RawMessage `json:"provider"`
	Model          json.RawMessage `json:"model"`
	Speed          json.RawMessage `json:"speed"`
	Effort         json.RawMessage `json:"effort"`
	PermissionMode json.RawMessage `json:"permission_mode"`
	ContextPolicy  json.RawMessage `json:"context_policy"`
	ConfigDir      json.RawMessage `json:"config_dir"`
	Runtime        json.RawMessage `json:"runtime"`
	Inherit        *bool           `json:"inherit"`
	Revision       *int64          `json:"revision"`
}

// patch reads set's value as the update's patch. inherit is the editor's Inherit or Follow: null for each field it
// clears, the profile and the runtime as they are.
func (u Use) patch(raw json.RawMessage) (Patch, error) {
	var v setValue
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return Patch{}, fmt.Errorf("value must be an object of only the fields to change (describe shows its schema): %v", err)
	}
	in := Patch{Revision: v.Revision, Provider: v.Provider, Model: v.Model, Effort: v.Effort, Speed: v.Speed, PermissionMode: v.PermissionMode,
		ConfigDir: v.ConfigDir, Runtime: v.Runtime, ContextPolicy: v.ContextPolicy}
	if v.Inherit != nil {
		if !*v.Inherit {
			return Patch{}, errors.New("inherit takes only true")
		}
		if v.Provider != nil || v.Model != nil || v.Effort != nil || v.Speed != nil || v.PermissionMode != nil || v.ContextPolicy != nil {
			return Patch{}, errors.New("send inherit without provider, model, effort, speed, permission_mode or context_policy")
		}
		null := json.RawMessage("null")
		in.Provider, in.Model, in.Effort, in.Speed = null, null, null, null
		if u.Kind == "launcher" {
			in.PermissionMode = null
		}
		if u.ContextPolicy {
			in.ContextPolicy = null
		}
	}
	if in.Provider == nil && in.Model == nil && in.Effort == nil && in.Speed == nil && in.PermissionMode == nil && in.ConfigDir == nil && in.Runtime == nil && in.ContextPolicy == nil {
		return Patch{}, errors.New("value names nothing to change")
	}
	if v.Revision != nil && *v.Revision < 0 {
		return Patch{}, errors.New("revision must be the one get returned")
	}
	return in, nil
}

// prepared is a change checked against the purpose as it was read.
type prepared struct {
	p     Purpose
	facts Facts
	out   planned
}

// errUnchanged stops a preparation that has nothing to change.
var errUnchanged = errors.New("unchanged")

// prepare reads purpose id and plans in against it under the lock, as Update does, without saving. fill checks the
// value against what was read; in takes the revision read unless it names one.
func (d *Domain) prepare(ctx context.Context, id string, in *Patch, fill func(Facts) error) (prepared, error) {
	d.deps.Lock.Lock()
	defer d.deps.Lock.Unlock()
	p, f := d.read(ctx, id)
	if f != nil {
		return prepared{}, f
	}
	r := prepared{p: p, facts: p.Facts()}
	if err := fill(r.facts); err != nil {
		return r, err
	}
	if in.Revision == nil {
		in.Revision = &r.facts.Revision
	}
	out, f := d.plan(ctx, p, *in)
	if f != nil {
		return r, f
	}
	r.out = out
	return r, nil
}

func (d *Domain) set(ctx context.Context, u Use, raw json.RawMessage) (*settings.Change, error) {
	in, err := u.patch(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", u.key(), err)
	}
	r, err := d.prepare(ctx, u.ID, &in, func(Facts) error { return nil })
	if err != nil {
		return nil, u.refusal(err)
	}
	if r.out.binding.Equal(r.facts.Override) {
		return &settings.Change{Summary: u.key() + " is unchanged."}, nil
	}
	before, after := r.facts.Effective, r.out.effective
	if after.Model == "" {
		after.Model = r.p.DefaultModel(after.Provider)
	}
	args := func(l i18n.Lang) i18n.Args {
		mark := func(own bool) string {
			if own {
				return " (" + i18n.T(l, "assistant-model_settings.own") + ")"
			}
			return " (" + i18n.T(l, "assistant-model_settings.inherited") + ")"
		}
		return i18n.Args{"purpose": d.deps.Name(l, u.ID), "key": u.key(),
			"before": bindingText(l, before) + mark(r.facts.Override.Provider != ""), "after": bindingText(l, after) + mark(r.out.binding.Provider != "")}
	}
	bypassing := r.out.binding.PermissionMode == bypass && r.facts.Override.PermissionMode != bypass
	card := func(l i18n.Lang) string { return i18n.T(l, "assistant-model_settings.change", args(l)) }
	if bypassing {
		card = func(l i18n.Lang) string { return i18n.T(l, "assistant-model_settings.change_bypass", args(l)) }
	}
	if approval.Settings(ctx).RequiresApproval(bypassing) {
		return &settings.Change{Card: card, RequiresApproval: true, Apply: func(ctx context.Context) (string, error) { return d.ownerCard(ctx, u, card, in) }}, nil
	}
	return &settings.Change{
		Card: card,
		Apply: func(ctx context.Context) (string, error) {
			if err := d.commit(ctx, u, in); err != nil {
				return "", u.refusal(err)
			}
			return fmt.Sprintf("Saved %s; it applies %s.", u.key(), u.applies()), nil
		},
	}, nil
}

// commit writes one persona_settings change of a model use through Update, exactly as Settings › Model configuration
// saves it. Every models.* and model_config.kb write passes here, so this one call is where the recovery guard of the
// RiskSelf uses goes (models.assistant and models.assistant.main: a live probe of the launcher on the main chat's
// computer before saving, probation until the next main turn succeeds, rollback when it fails).
func (d *Domain) commit(ctx context.Context, u Use, in Patch) *Failure {
	if !u.self() || d.deps.Guard == nil {
		return d.Update(ctx, u.ID, in)
	}
	launcher, model := in.target()
	var f *Failure
	err := d.deps.Guard(ctx, u.key(), launcher, model, func(ctx context.Context) error {
		if f = d.Update(ctx, u.ID, in); f != nil {
			return f
		}
		return nil
	})
	switch {
	case f != nil:
		return f
	case err != nil:
		return fail(http.StatusBadRequest, err)
	}
	return nil
}

// target is the launcher and model a change names: a launcher provider's name ("launcher.<name>") and the model, ""
// for what it leaves as it is.
func (in Patch) target() (launcher, model string) {
	var provider string
	if json.Unmarshal(in.Provider, &provider) == nil {
		launcher, _ = strings.CutPrefix(provider, "launcher.")
		if launcher == provider {
			launcher = ""
		}
	}
	_ = json.Unmarshal(in.Model, &model)
	return launcher, model
}

// ownerCard saves a change only once the owner allows it on a native card: one to bypassPermissions (a conversation may
// not grant itself, or what it starts, a mode that skips every permission prompt), and any on a call marked
// approval.OwnerOnly.
func (d *Domain) ownerCard(ctx context.Context, u Use, card func(i18n.Lang) string, in Patch) (string, error) {
	now := d.deps.Now().UTC()
	shown, _ := json.Marshal(map[string]string{"setting": u.key(), "action": "set"})
	ix := proto.Interaction{ID: "ix_" + strings.ToLower(rand.Text()), Kind: proto.IxPermission, ToolName: "persona_settings", ToolInput: shown,
		Summary: card(d.deps.Language(ctx)), SessionTitle: "Persona", CreatedAt: now, ExpiresAt: now.Add(cardWait)}
	op := approval.Operation{NativeOnly: true, Replacement: u.key(), Denied: "The owner declined: " + u.key() + " is unchanged.",
		Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
			if !r.UserAllowed() {
				return "", approval.ErrStale
			}
			f := d.commit(ctx, u, in)
			switch {
			case f == nil:
				return fmt.Sprintf("The owner allowed it: saved %s; it applies %s.", u.key(), u.applies()), nil
			case f.Status == http.StatusConflict:
				return "", fmt.Errorf("%w: %v", approval.ErrStale, u.refusal(f))
			case f.Status == http.StatusBadRequest:
				return "", fmt.Errorf("%w: %v", approval.ErrNotApplied, u.refusal(f))
			}
			return "", u.refusal(f)
		}}
	out, err := d.deps.Approve(ctx, ix, op)
	if err != nil {
		return "", fmt.Errorf("%s: this change waits for the owner's native card, which could not be shown (%v); nothing changed", u.key(), err)
	}
	return out.Text, nil
}

// refusal is a failed preparation or update as the model reads it: in English, with what to do instead.
func (u Use) refusal(err error) error {
	if code, _ := contextpolicy.ErrorDetails(err); code != "" {
		return err
	}
	var f *Failure
	if !errors.As(err, &f) {
		return fmt.Errorf("%s: %w", u.key(), err)
	}
	text := i18n.Localize(f.Err, i18n.En)
	switch {
	case f.Status == http.StatusConflict:
		return fmt.Errorf("%s changed after it was read, so nothing was saved; get it again: %s", u.key(), text)
	case f.Status == http.StatusBadRequest && !u.Own:
		return fmt.Errorf("%s: %s: it follows %s%s, so set that key instead", u.key(), text, keyPrefix, u.Parent)
	case f.Status == http.StatusBadRequest:
		return fmt.Errorf("%s: %s; nothing was saved (get lists provider_ids and fields)", u.key(), text)
	}
	return fmt.Errorf("%s: %s", u.key(), text)
}

// test is Model Settings' "Test connection" of one provider the use may run on: one bounded check, nothing saved, and
// an ordinary result even when the check fails.
func (d *Domain) test(ctx context.Context, key, id string, raw json.RawMessage, listed string) (*settings.Change, error) {
	provider, err := providerValue(raw, listed)
	if err != nil {
		return nil, err
	}
	p, err := d.deps.Read(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := choice(key, p.Facts().ProviderIDs, provider); err != nil {
		return nil, err
	}
	machine, check, err := p.Test(ctx, provider)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(map[string]any{"key": key, "provider": provider, "machine": machine, "check": check})
	if err != nil {
		return nil, err
	}
	return &settings.Change{Summary: string(out)}, nil
}

func providerValue(raw json.RawMessage, listed string) (string, error) {
	var provider string
	if len(raw) == 0 || json.Unmarshal(raw, &provider) != nil || strings.TrimSpace(provider) != provider || provider == "" || len(provider) > 512 || strings.ContainsAny(provider, "\r\n\x00") {
		return "", errors.New("value must be one provider ID string from get's " + listed)
	}
	return provider, nil
}

// choice is checked before a card, a save or a probe: an unknown or incompatible provider neither asks the owner nor
// costs a request, and the refusal says what is configured.
func choice(key string, ids []string, provider string) error {
	for _, id := range ids {
		if id == provider {
			return nil
		}
	}
	choices := strings.Join(ids, ", ")
	if choices == "" {
		choices = "(none configured)"
	}
	return fmt.Errorf("%q is not a valid provider for %s; valid configured providers: %s", provider, key, choices)
}

// bindingText is a binding as a card shows it, in l.
func bindingText(l i18n.Lang, b Binding) string {
	none := i18n.T(l, "assistant-settings_tool.none")
	text := cmp.Or(b.Provider, none) + " · " + cmp.Or(b.Model, none)
	if b.Speed != "" {
		text += " · speed=" + b.Speed
	}
	if b.Effort != "" {
		text += " · effort=" + b.Effort
	}
	if b.PermissionMode != "" {
		text += " · permission_mode=" + b.PermissionMode
	}
	if b.ConfigDir != "" {
		text += " · config_dir=" + b.ConfigDir
	}
	return text
}
