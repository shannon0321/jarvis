package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func profileStoreSnapshot(st *memStore) (map[string][]byte, int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return maps.Clone(st.vals), st.puts
}

func requireProfileStoreUnchanged(t *testing.T, st *memStore, values map[string][]byte, puts int) {
	t.Helper()
	got, n := profileStoreSnapshot(st)
	if !reflect.DeepEqual(got, values) || n != puts {
		t.Fatalf("failed or no-op operation changed stored settings: writes %d -> %d", puts, n)
	}
}

func storeProfiles(t *testing.T, st *downStore, profiles ...ModelProfile) {
	t.Helper()
	if err := st.PutSetting(context.Background(), models.ProfilesKey, models.ProfileSet{Revision: 1, Profiles: profiles}); err != nil {
		t.Fatal(err)
	}
}

// The first read of the tiers makes the templates: tiers of the configuration of that moment, with one profile in use so
// that they work from the start. Nothing else is written, then or on the next read.
func TestModelTiersSeedFromTheCurrentConfiguration(t *testing.T) {
	s, f, st := modelService(t)
	ctx := context.Background()
	putLaunchers(t, s, storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "current", Model: "test-current", BaseURL: "https://example.invalid"}})
	for id, binding := range map[string]ModelBinding{
		"assistant": {Provider: "launcher.current", Model: "test-chat", ConfigDir: assistantConfigDirLegacy},
		"agent.new": {Provider: "launcher.current", Model: "test-agents"},
	} {
		if err := st.PutSetting(ctx, modelRecordKey(id), modelRecord{Revision: 3, Binding: binding}); err != nil {
			t.Fatal(err)
		}
	}
	before, puts := profileStoreSnapshot(st.memStore)
	text, err := s.getModelTiers(ctx)
	if err != nil || !strings.Contains(text, "strong") || !strings.Contains(text, "test-agents") {
		t.Fatalf("tiers: %q, %v", text, err)
	}
	ps, state := storedTiers(t, s)
	if ps.Revision != 1 || len(ps.Profiles) != 2 || state.Active != models.SeededProfile || len(state.Events) != 1 ||
		state.Events[0].Action != "seed" || state.Events[0].By.Kind != "system" {
		t.Fatalf("seeding: %+v, %+v", ps, state)
	}
	for _, p := range ps.Profiles {
		strong, standard := p.Tiers["strong"], p.Tiers["standard"]
		if strong.Description == "" || standard.Description == "" {
			t.Fatalf("seeded tiers say nothing of when to use them: %+v", p.Tiers)
		}
		strong.Description, standard.Description = "", ""
		if strong != (ModelTier{Launcher: "current", Model: "test-chat"}) || standard != (ModelTier{Launcher: "current", Model: "test-agents"}) {
			t.Fatalf("tiers are not the current configuration: %+v", p.Tiers)
		}
	}
	after, n := profileStoreSnapshot(st.memStore)
	delete(after, models.ProfilesKey)
	delete(after, models.ProfileStateKey)
	if !reflect.DeepEqual(before, after) || n != puts+2 { // the profiles and the state, in one transaction
		t.Fatal("seeding reset model defaults or changed another setting")
	}
	if f.eventTypes() != "" || len(f.managed) != 0 {
		t.Fatal("seeding caused side effects")
	}
	before, puts = profileStoreSnapshot(st.memStore)
	if again, err := s.getModelTiers(ctx); err != nil || again != text {
		t.Fatalf("second read: %q, %v", again, err)
	}
	requireProfileStoreUnchanged(t, st.memStore, before, puts)
}

// Profiles stored while a profile could be switched to hold copies of the configuration and what a switch replaced. They
// read as before, and an edit of their tiers keeps the history and drops the copies.
func TestProfilesStoredWithTheOldCopiesStillWork(t *testing.T) {
	s, _, st := modelService(t)
	ctx := context.Background()
	if err := st.PutSettings(ctx, map[string]any{
		models.ProfilesKey: json.RawMessage(`{"revision":3,"profiles":[{"id":"economy","name":"Economy","purposes":{"agent.new":{"provider":"launcher.gone"}},
			"launchers":{"gone":{"model":"m"}},"tiers":{"fast":{"launcher":"claude"}}}]}`),
		models.ProfileStateKey: json.RawMessage(`{"active":"economy","previous":{"profile":"performance","at":"2026-01-01T00:00:00Z"},
			"events":[{"at":"2026-01-01T00:00:00Z","action":"switch","to":"economy","by":{"kind":"device"}}]}`),
	}); err != nil {
		t.Fatal(err)
	}
	if tier, err := s.tierModel(ctx, "fast"); err != nil || tier.Launcher != "claude" {
		t.Fatalf("tier: %+v, %v", tier, err)
	}
	change, err := s.setModelTiers(ctx, json.RawMessage(`{"profiles":["economy"],"tier":"fast","model":"opus"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := change.apply(ctx); err != nil {
		t.Fatal(err)
	}
	stored, _ := profileStoreSnapshot(st.memStore)
	profiles, state := string(stored[models.ProfilesKey]), string(stored[models.ProfileStateKey])
	if !strings.Contains(profiles, `"opus"`) || strings.Contains(profiles, "purposes") || strings.Contains(profiles, "launchers") ||
		!strings.Contains(state, `"switch"`) || strings.Contains(state, "previous") {
		t.Fatalf("after an edit: %s\n%s", profiles, state)
	}
}

// profileFailureStore fails one read or the entire atomic batch, without bypassing memStore's atomic behavior.
type profileFailureStore struct {
	*memStore
	readKey    string
	writeError error
	readError  error
	batches    int
}

// Embedding only Store deliberately hides PutSettings, like a store without transaction support.
type nonAtomicProfileStore struct{ Store }

func TestModelProfileAtomicMemoryStoreAndDownStore(t *testing.T) {
	ctx := context.Background()
	st := &memStore{}
	if err := st.PutSetting(ctx, "original", "before"); err != nil {
		t.Fatal(err)
	}
	before, puts := profileStoreSnapshot(st)
	if err := st.PutSettings(ctx, map[string]any{"original": "after", "invalid": make(chan int)}); err == nil {
		t.Fatal("invalid JSON value was accepted")
	}
	requireProfileStoreUnchanged(t, st, before, puts)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := st.PutSettings(cancelled, map[string]any{"original": "after"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	requireProfileStoreUnchanged(t, st, before, puts)
	down := &downStore{memStore: st}
	down.failing(true)
	if err := down.PutSettings(ctx, map[string]any{"original": "after"}); err == nil {
		t.Fatal("downStore bypassed atomic failure")
	}
	requireProfileStoreUnchanged(t, st, before, puts)
	down.failing(false)
	if err := down.PutSettings(ctx, map[string]any{"original": "after", "second": true}); err != nil {
		t.Fatal(err)
	}
	if values, n := profileStoreSnapshot(st); len(values) != 2 || n != puts+2 {
		t.Fatal("atomic batch was not committed")
	}
}

// Other Manager integration tests build persisted profile fixtures with these types.
type modelProfiles = models.ProfileSet
type modelProfileState = models.ProfileState

const modelProfilesKey = models.ProfilesKey
const modelProfileStateKey = models.ProfileStateKey
