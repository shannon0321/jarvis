package modelconfig

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var (
	errConflict = errors.New("saved at another revision")
	errNotFound = errors.New("no such purpose")
)

// world is a model configuration of five uses: two launcher categories with a profile and without, an API category,
// a use that follows the API category, and the main conversation's own use.
type world struct {
	mu    sync.Mutex
	uses  map[string]*Facts
	base  map[string]Binding
	saves []string
	// cards are the owner cards asked; answer is how the owner answers them: allow, deny or "" (none can be shown).
	cards  []proto.Interaction
	ops    []approval.Operation
	answer string
}

func newWorld() (*world, *Domain) {
	launcherFields := []string{"provider", "model", "effort", "permission_mode"}
	w := &world{answer: "allow", uses: map[string]*Facts{
		"assistant": {ID: "assistant", Kind: "launcher", Revision: 3, Override: Binding{Provider: "launcher.claude", Model: "first"},
			Fields: launcherFields, ProviderIDs: []string{"launcher.claude", "launcher.codex"}, ConfigDirs: ConfigDirs()},
		"agent.new": {ID: "agent.new", Kind: "launcher", Revision: 1, Fields: launcherFields, ProviderIDs: []string{"launcher.claude", "launcher.codex"}},
		"kb": {ID: "kb", Kind: "api", Revision: 2, Override: Binding{Provider: "launcher.api", Effort: "low"}, Fields: []string{"provider", "model", "effort"},
			ProviderIDs: []string{"launcher.api", "launcher.other", "launcher.plain"}},
		"inbox.draft":    {ID: "inbox.draft", Kind: "api", Revision: 2, Fields: []string{}, ProviderIDs: []string{"launcher.api", "launcher.other"}},
		"assistant.main": {ID: "assistant.main", Kind: "launcher", Fields: launcherFields, ProviderIDs: []string{"launcher.claude", "launcher.codex"}},
	}, base: map[string]Binding{
		"assistant": {Provider: "launcher.claude"}, "agent.new": {Provider: "launcher.claude"}, "kb": {Provider: "legacy.kb", Model: "hub"},
		"inbox.draft": {Provider: "launcher.api"}, "assistant.main": {Provider: "launcher.claude"},
	}}
	for id, f := range w.uses {
		f.Effective = merge(w.base[id], f.Override)
	}
	d := New(Dependencies{
		Read: func(_ context.Context, id string) (Purpose, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			f, ok := w.uses[id]
			if !ok {
				return nil, errNotFound
			}
			return purpose{w: w, facts: *f}, nil
		},
		Lock: &sync.Mutex{}, NotFound: errNotFound, Conflict: errConflict,
		ModelID: func(m string) error {
			if strings.Contains(m, " ") {
				return errors.New("not a model id")
			}
			return nil
		},
		Uses: []Use{{ID: "assistant", Kind: "launcher", Own: true, ConfigDirs: true}, {ID: "agent.new", Kind: "launcher", Own: true},
			{ID: "kb", Kind: "api", Own: true}, {ID: "inbox.draft", Kind: "api", Parent: "kb"},
			{ID: "assistant.main", Kind: "launcher", Parent: "assistant", Own: true}},
		Name:     func(_ i18n.Lang, id string) string { return "use " + id },
		Language: func(context.Context) i18n.Lang { return i18n.En },
		Approve:  w.approve,
		Now:      func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	})
	return w, d
}

func merge(base, over Binding) Binding {
	if over.Provider != "" && over.Provider != base.Provider {
		base = Binding{Provider: over.Provider, ConfigDir: base.ConfigDir}
	}
	for _, f := range []struct {
		dst *string
		v   string
	}{{&base.Model, over.Model}, {&base.Effort, over.Effort}, {&base.PermissionMode, over.PermissionMode}, {&base.ConfigDir, over.ConfigDir}} {
		if f.v != "" {
			*f.dst = f.v
		}
	}
	return base
}

func (w *world) approve(ctx context.Context, ix proto.Interaction, op approval.Operation) (approval.Outcome, error) {
	w.cards, w.ops = append(w.cards, ix), append(w.ops, op)
	yes := true
	switch w.answer {
	case "allow":
		text, err := op.Apply(ctx, proto.Resolution{Allow: &yes})
		return approval.Outcome{Text: text}, err
	case "deny":
		return approval.Outcome{Text: op.Denied}, nil
	}
	return approval.Outcome{}, errors.New("no live conversation")
}

func (w *world) binding(id string) (Binding, int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.uses[id].Override, w.uses[id].Revision
}

// purpose is one use as it was read.
type purpose struct {
	w     *world
	facts Facts
}

func (p purpose) Facts() Facts { return p.facts }

func (p purpose) Effective(_ context.Context, b Binding) (Binding, error) {
	return merge(p.w.base[p.facts.ID], b), nil
}

func (p purpose) Validate(_ context.Context, b Binding) error {
	if !slices.Contains(p.facts.ProviderIDs, b.Provider) {
		return errors.New("provider not offered")
	}
	return nil
}

func (p purpose) TakesEffort(_ context.Context, b Binding) error {
	if b.Provider == "launcher.plain" {
		return errors.New("no effort on this connection")
	}
	return nil
}

func (p purpose) Candidates(context.Context, json.RawMessage) (any, error) {
	return nil, errors.New("candidates belong to an extension's purpose")
}

func (p purpose) Save(_ context.Context, b, effective Binding, _ any, _ bool) error {
	p.w.mu.Lock()
	defer p.w.mu.Unlock()
	f := p.w.uses[p.facts.ID]
	if f.Revision != p.facts.Revision {
		return errConflict
	}
	f.Override, f.Effective, f.Revision = b, effective, f.Revision+1
	p.w.saves = append(p.w.saves, p.facts.ID)
	return nil
}

func (p purpose) DefaultModel(provider string) string { return provider + "-default" }

func (p purpose) Test(_ context.Context, provider string) (string, proto.LauncherCheck, error) {
	return "mac", proto.LauncherCheck{OK: true, Model: p.DefaultModel(provider)}, nil
}

func (p purpose) View(context.Context) (any, any) {
	return map[string]any{"id": p.facts.ID, "provider_ids": p.facts.ProviderIDs}, p.facts.ProviderIDs
}

func rev(n int64) *int64 { return &n }

func TestUpdateRefusesWhatTheRouteRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, id string
		in       Patch
		status   int
	}{
		{"no revision", "kb", Patch{Model: json.RawMessage(`"x"`)}, http.StatusBadRequest},
		{"negative revision", "kb", Patch{Revision: rev(-1), Model: json.RawMessage(`"x"`)}, http.StatusBadRequest},
		{"no such purpose", "nope", Patch{Revision: rev(0)}, http.StatusNotFound},
		{"a use that follows its category", "inbox.draft", Patch{Revision: rev(2), Model: json.RawMessage(`"x"`)}, http.StatusBadRequest},
		{"a stale revision", "kb", Patch{Revision: rev(1), Model: json.RawMessage(`"x"`)}, http.StatusConflict},
		{"a profile where none is offered", "agent.new", Patch{Revision: rev(1), ConfigDir: json.RawMessage(`"legacy"`)}, http.StatusBadRequest},
		{"a permission mode on an API use", "kb", Patch{Revision: rev(2), PermissionMode: json.RawMessage(`"plan"`)}, http.StatusBadRequest},
		{"a field that is no string", "kb", Patch{Revision: rev(2), Model: json.RawMessage(`3`)}, http.StatusBadRequest},
		{"an external launcher", "kb", Patch{Revision: rev(2), Provider: json.RawMessage(`"launcher.persona_ext_0123456789abcdef0123456789abcdef"`)}, http.StatusBadRequest},
		{"candidates outside an extension", "kb", Patch{Revision: rev(2), Candidates: json.RawMessage(`null`)}, http.StatusBadRequest},
		{"a launcher model that is no model id", "agent.new", Patch{Revision: rev(1), Model: json.RawMessage(`"two words"`)}, http.StatusBadRequest},
		{"an effort the connection does not take", "kb", Patch{Revision: rev(2), Provider: json.RawMessage(`"launcher.plain"`), Effort: json.RawMessage(`"high"`)}, http.StatusBadRequest},
		{"a provider the use does not offer", "kb", Patch{Revision: rev(2), Provider: json.RawMessage(`"launcher.missing"`)}, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, d := newWorld()
			f := d.Update(t.Context(), tc.id, tc.in)
			if f == nil || f.Status != tc.status {
				t.Fatalf("got %+v, want status %d", f, tc.status)
			}
			if len(w.saves) != 0 {
				t.Fatalf("a refused update saved %v", w.saves)
			}
		})
	}
}

func TestUpdateSavesASparsePatchAtItsRevision(t *testing.T) {
	t.Parallel()
	w, d := newWorld()
	if f := d.Update(t.Context(), "kb", Patch{Revision: rev(2), Model: json.RawMessage(`"chosen"`), Runtime: json.RawMessage(`"cli"`)}); f != nil {
		t.Fatal(f)
	}
	if b, r := w.binding("kb"); b != (Binding{Provider: "launcher.api", Model: "chosen", Effort: "low"}) || r != 3 {
		t.Fatalf("saved %+v at %d", b, r)
	}
	if f := d.Update(t.Context(), "kb", Patch{Revision: rev(3), Provider: json.RawMessage(`"launcher.other"`)}); f != nil {
		t.Fatal(f)
	}
	if b, _ := w.binding("kb"); b != (Binding{Provider: "launcher.other"}) {
		t.Fatalf("another provider kept the old provider's fields: %+v", b)
	}
	if f := d.Update(t.Context(), "assistant", Patch{Revision: rev(3), ConfigDir: json.RawMessage(`"legacy"`)}); f != nil {
		t.Fatal(f)
	}
	if f := d.Update(t.Context(), "assistant", Patch{Revision: rev(4), ConfigDir: json.RawMessage(`"private"`)}); f != nil {
		t.Fatal(f)
	}
	if b, _ := w.binding("assistant"); b.ConfigDir != "" {
		t.Fatalf("the private profile is stored as none: %+v", b)
	}
	// Clearing every field saves the empty binding without validating a provider.
	if f := d.Update(t.Context(), "agent.new", Patch{Revision: rev(1), Provider: json.RawMessage(`null`), Model: json.RawMessage(`null`)}); f != nil {
		t.Fatal(f)
	}
}

func entryOf(t *testing.T, d *Domain, key string) settings.Entry {
	t.Helper()
	for _, e := range d.Entries() {
		if e.Key == key {
			return e
		}
	}
	t.Fatalf("no entry %s", key)
	return settings.Entry{}
}

func TestEveryUseHasAKeyWithItsRiskSchemaAndRevert(t *testing.T) {
	t.Parallel()
	_, d := newWorld()
	var keys []string
	for _, e := range d.Entries() {
		keys = append(keys, e.Key)
	}
	want := []string{"models.assistant", "models.agent.new", "model_config.kb", "models.kb", "models.inbox.draft", "models.assistant.main"}
	if !slices.Equal(keys, want) {
		t.Fatalf("keys %v, want %v", keys, want)
	}
	for _, key := range want[3:] {
		e := entryOf(t, d, key)
		var schema map[string]any
		if err := json.Unmarshal(e.Meta.Schema, &schema); err != nil || e.About == "" || e.Meta.Applies == "" {
			t.Fatalf("%s: schema %s (%v), about %q, applies %q", key, e.Meta.Schema, err, e.About, e.Meta.Applies)
		}
	}
	for key, risk := range map[string]string{"models.assistant": settings.RiskSelf, "models.assistant.main": settings.RiskSelf, "models.agent.new": settings.RiskNormal, "models.kb": settings.RiskNormal} {
		e := entryOf(t, d, key)
		if e.Meta.Risk != risk || (risk == settings.RiskSelf) != (e.Meta.Preflight != "") || e.Meta.Raw == nil || !slices.Equal(e.Actions, []string{"get", "set", "test"}) {
			t.Errorf("%s: %+v actions %v", key, e.Meta, e.Actions)
		}
	}
	follows := entryOf(t, d, "models.inbox.draft")
	if follows.Meta.Raw != nil || !slices.Equal(follows.Actions, []string{"get", "test"}) || !strings.Contains(follows.About, "models.kb") {
		t.Fatalf("a use that follows its category: %+v %v %q", follows.Meta, follows.Actions, follows.About)
	}
	for key, has := range map[string][]string{"models.assistant": {"permission_mode", "config_dir", "inherit"}, "models.kb": {"inherit", "effort"}} {
		for _, field := range has {
			if !strings.Contains(string(entryOf(t, d, key).Meta.Schema), `"`+field+`"`) {
				t.Errorf("%s schema lacks %s", key, field)
			}
		}
	}
	if strings.Contains(string(entryOf(t, d, "models.kb").Meta.Schema), "permission_mode") {
		t.Error("an API use offers a permission mode")
	}
}

func set(t *testing.T, d *Domain, key, value string) (*settings.Change, error) {
	t.Helper()
	return entryOf(t, d, key).Prepare(t.Context(), "set", json.RawMessage(value))
}

func TestSetChangesOnlyTheNamedFields(t *testing.T) {
	t.Parallel()
	w, d := newWorld()
	change, err := set(t, d, "models.assistant", `{"model":"second","effort":"high","runtime":"cli"}`)
	if err != nil {
		t.Fatal(err)
	}
	card := change.Card(i18n.En)
	for _, want := range []string{"launcher.claude · first", "launcher.claude · second · effort=high", "models.assistant"} {
		if !strings.Contains(card, want) {
			t.Errorf("card %q lacks %q", card, want)
		}
	}
	if len(w.saves) != 0 {
		t.Fatal("prepared a change by saving it")
	}
	if _, err := change.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if b, r := w.binding("assistant"); b != (Binding{Provider: "launcher.claude", Model: "second", Effort: "high"}) || r != 4 {
		t.Fatalf("saved %+v at %d", b, r)
	}
	if change, err := set(t, d, "models.assistant", `{"model":"second"}`); err != nil || change.Apply != nil || !strings.Contains(change.Summary, "unchanged") {
		t.Fatalf("an unchanged value: %+v %v", change, err)
	}
}

func TestSetInheritClearsTheUsesOwnChoice(t *testing.T) {
	t.Parallel()
	w, d := newWorld()
	change, err := set(t, d, "models.assistant", `{"config_dir":"legacy"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := change.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	change, err = set(t, d, "models.assistant", `{"inherit":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if card := change.Card(i18n.En); !strings.Contains(card, "(inherited)") || !strings.Contains(card, "(set for this use)") {
		t.Fatalf("inherit card %q", card)
	}
	if _, err := change.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if b, _ := w.binding("assistant"); b != (Binding{ConfigDir: ConfigDirLegacy}) {
		t.Fatalf("inherit kept more than the profile: %+v", b)
	}
	for _, bad := range []string{`{"inherit":false}`, `{"inherit":true,"provider":"launcher.codex"}`, `{"temperature":1}`, `{}`, `null`, `"launcher.codex"`, `{"revision":-1,"model":"x"}`} {
		if _, err := set(t, d, "models.assistant", bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestSetRefusesBeforeSavingAndOnAStaleRevision(t *testing.T) {
	t.Parallel()
	w, d := newWorld()
	for value, want := range map[string]string{
		`{"provider":"launcher.missing"}`: "provider not offered",
		`{"model":"two words"}`:           "not a model id",
		`{"revision":2,"model":"x"}`:      "changed after it was read",
	} {
		if _, err := set(t, d, "models.agent.new", value); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", value, err, want)
		}
	}
	if _, err := set(t, d, "models.inbox.draft", `{"model":"x"}`); err == nil || !strings.Contains(err.Error(), "set that key instead") || !strings.Contains(err.Error(), "models.kb") {
		t.Errorf("a use that follows its category: %v", err)
	}
	// Prepared at revision 2, then saved by someone else: the prepared change refuses.
	change, err := set(t, d, "models.kb", `{"model":"mine"}`)
	if err != nil {
		t.Fatal(err)
	}
	if f := d.Update(t.Context(), "kb", Patch{Revision: rev(2), Model: json.RawMessage(`"theirs"`)}); f != nil {
		t.Fatal(f)
	}
	if _, err := change.Apply(t.Context()); err == nil || !strings.Contains(err.Error(), "changed after it was read") {
		t.Fatalf("a stale change applied: %v", err)
	}
	if b, _ := w.binding("kb"); b.Model != "theirs" || len(w.saves) != 1 {
		t.Fatalf("the stale change overwrote %+v (%v)", b, w.saves)
	}
}

func TestRevertValueRestoresTheBinding(t *testing.T) {
	t.Parallel()
	w, d := newWorld()
	for _, key := range []string{"models.assistant", "models.kb", "models.assistant.main"} {
		e := entryOf(t, d, key)
		before, err := e.Meta.Raw(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		id := strings.TrimPrefix(key, "models.")
		was, _ := w.binding(id)
		change, err := e.Prepare(t.Context(), "set", json.RawMessage(`{"provider":"`+w.uses[id].ProviderIDs[1]+`","model":"other"}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := change.Apply(t.Context()); err != nil {
			t.Fatal(err)
		}
		change, err = e.Prepare(t.Context(), "set", before)
		if err != nil {
			t.Fatalf("%s: revert value %s: %v", key, before, err)
		}
		if _, err := change.Apply(t.Context()); err != nil {
			t.Fatal(err)
		}
		if now, _ := w.binding(id); now != was {
			t.Fatalf("%s: revert to %s gave %+v, want %+v", key, before, now, was)
		}
	}
}

func TestBypassPermissionsWaitsForTheOwnersCard(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{"allow", "deny", ""} {
		t.Run("answer "+answer, func(t *testing.T) {
			t.Parallel()
			w, d := newWorld()
			w.answer = answer
			change, err := set(t, d, "models.agent.new", `{"permission_mode":"bypassPermissions"}`)
			if err != nil {
				t.Fatal(err)
			}
			if len(w.cards) != 0 || len(w.saves) != 0 {
				t.Fatal("preparing (and a dry run) asked or saved")
			}
			text, err := change.Apply(t.Context())
			if len(w.cards) != 1 || !w.ops[0].NativeOnly || w.cards[0].ToolName != "persona_settings" || w.cards[0].Kind != proto.IxPermission ||
				!strings.Contains(w.cards[0].Summary, "bypassPermissions") || w.cards[0].ExpiresAt.Sub(w.cards[0].CreatedAt) != cardWait {
				t.Fatalf("card %+v", w.cards)
			}
			b, _ := w.binding("agent.new")
			switch answer {
			case "allow":
				if err != nil || b.PermissionMode != bypass || !strings.Contains(text, "allowed") {
					t.Fatalf("allowed: %q %v %+v", text, err, b)
				}
			case "deny":
				if err != nil || b.PermissionMode != "" || !strings.Contains(text, "declined") {
					t.Fatalf("denied: %q %v %+v", text, err, b)
				}
			default:
				if err == nil || b.PermissionMode != "" {
					t.Fatalf("no card: %q %v %+v", text, err, b)
				}
			}
		})
	}
	w, d := newWorld()
	change, err := set(t, d, "models.agent.new", `{"permission_mode":"plan"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := change.Apply(t.Context()); err != nil || len(w.cards) != 0 {
		t.Fatalf("another permission mode asked the owner: %v %d", err, len(w.cards))
	}
}

func TestTestChecksOnlyAnOfferedProvider(t *testing.T) {
	t.Parallel()
	w, d := newWorld()
	for _, key := range []string{"models.kb", "models.inbox.draft", "model_config.kb"} {
		if _, err := entryOf(t, d, key).Prepare(t.Context(), "test", json.RawMessage(`"launcher.missing"`)); err == nil || !strings.Contains(err.Error(), "launcher.other") {
			t.Errorf("%s tested an unoffered provider: %v", key, err)
		}
		change, err := entryOf(t, d, key).Prepare(t.Context(), "test", json.RawMessage(`"launcher.other"`))
		if err != nil || change.Apply != nil || !strings.Contains(change.Summary, `"key":"`+key+`"`) || !strings.Contains(change.Summary, `"ok":true`) {
			t.Errorf("%s: %+v %v", key, change, err)
		}
	}
	if len(w.saves) != 0 {
		t.Fatalf("a test saved %v", w.saves)
	}
}

func TestLegacyKeyKeepsItsProviderValue(t *testing.T) {
	t.Parallel()
	w, d := newWorld()
	e := entryOf(t, d, "model_config.kb")
	if e.Meta.Raw != nil || e.Value == "" {
		t.Fatalf("the legacy key changed its definition: %+v", e)
	}
	if change, err := e.Prepare(t.Context(), "set", json.RawMessage(`"launcher.api"`)); err != nil || !strings.Contains(change.Summary, "already has provider") {
		t.Fatalf("unchanged provider: %+v %v", change, err)
	}
	if _, err := e.Prepare(t.Context(), "set", json.RawMessage(`{"provider":"launcher.other"}`)); err == nil {
		t.Fatal("the legacy key took an object")
	}
	change, err := e.Prepare(t.Context(), "set", json.RawMessage(`"launcher.other"`))
	if err != nil {
		t.Fatal(err)
	}
	if card := change.Card(i18n.En); !strings.Contains(card, "launcher.api · (none) · effort=low (set for this group) → launcher.other · launcher.other-default") {
		t.Fatalf("card %q", card)
	}
	text, err := change.Apply(t.Context())
	if err != nil || !strings.Contains(text, `"key":"model_config.kb"`) {
		t.Fatalf("%q %v", text, err)
	}
	if b, _ := w.binding("kb"); b != (Binding{Provider: "launcher.other"}) {
		t.Fatalf("saved %+v", b)
	}
	got, err := entryOf(t, d, "models.kb").Get(t.Context())
	if err != nil || !strings.HasPrefix(got, `{"key":"models.kb","effective":{"provider":"launcher.other"}`) || !strings.Contains(got, `"inherits":false`) {
		t.Fatalf("models.kb reads %s %v", got, err)
	}
}

// The uses the main conversation runs on save through the guard (a live check, then probation); the others do not.
func TestMainUsesSaveThroughTheGuard(t *testing.T) {
	t.Parallel()
	w, d := newWorld()
	type call struct{ key, launcher, model string }
	var calls []call
	d.deps.Guard = func(ctx context.Context, key, launcher, model string, save func(context.Context) error) error {
		calls = append(calls, call{key, launcher, model})
		if launcher == "codex" {
			return errors.New("not saved: the launcher's check failed")
		}
		return save(ctx)
	}
	change, err := set(t, d, "models.assistant.main", `{"provider":"launcher.codex","model":"m2"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := change.Apply(t.Context()); err == nil || !strings.Contains(err.Error(), "check failed") || len(w.saves) != 0 {
		t.Fatalf("a refused main use: %v after saves %v", err, w.saves)
	}
	change, err = set(t, d, "models.assistant", `{"model":"second"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := change.Apply(t.Context()); err != nil || len(w.saves) != 1 {
		t.Fatalf("a checked main use: %v after saves %v", err, w.saves)
	}
	change, err = set(t, d, "models.agent.new", `{"provider":"launcher.codex"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := change.Apply(t.Context()); err != nil || len(w.saves) != 2 {
		t.Fatalf("a use Main does not run on: %v after saves %v", err, w.saves)
	}
	want := []call{{"models.assistant.main", "codex", "m2"}, {"models.assistant", "", "second"}}
	if len(calls) != len(want) || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("guard calls %+v, want %+v", calls, want)
	}
}

func TestGetKeepsProviderIDsAndDescribeKeepsTheCatalog(t *testing.T) {
	t.Parallel()
	_, d := newWorld()
	e := entryOf(t, d, "models.kb")
	current, err := e.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(current), &got); err != nil {
		t.Fatal(err)
	}
	if _, included := got["providers"]; included || string(got["provider_ids"]) != `["launcher.api","launcher.other","launcher.plain"]` {
		t.Fatalf("model get = %s", current)
	}
	described, err := e.DescribeCurrent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var description view
	if err := json.Unmarshal([]byte(described), &description); err != nil || description.Providers == nil {
		t.Fatalf("model describe value = %s, %v", described, err)
	}
}
