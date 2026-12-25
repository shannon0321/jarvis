package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/pgjson"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func standingRegistryGrant() StandingAuthorization {
	return StandingAuthorization{MachineID: "box", Directory: "/code/example", Actions: []string{"merge"}, Conditions: []string{"ci_green", "no_conflicts"}, Quote: "Merge the example project when checks pass and there are no conflicts.", Source: "main conversation, user message", Reversible: true}
}

func TestStandingAuthorizationRejectsBroadOrMutatedGrants(t *testing.T) {
	for _, dir := range []string{"/", "/code", "~/code/example", "relative/path", "/code/*", "/code/app/../other", "/code/example/"} {
		grant := standingRegistryGrant()
		grant.Directory = dir
		if _, err := prepareStandingChange(StandingAuthorizations{}, StandingAuthorizations{Authorizations: []StandingAuthorization{grant}}, time.Now()); err == nil {
			t.Errorf("broad/ambiguous: %q", dir)
		}
	}
	for _, field := range []string{"machine", "actions", "quote", "source"} {
		grant := standingRegistryGrant()
		switch field {
		case "machine":
			grant.MachineID = ""
		case "actions":
			grant.Actions = []string{"all"}
		case "quote":
			grant.Quote = ""
		case "source":
			grant.Source = ""
		}
		if err := checkStandingGrant(grant); err == nil {
			t.Errorf("invalid %s", field)
		} else if field == "actions" && !strings.Contains(err.Error(), "merge, push, deploy-test, deploy-production, send, delete, spend") {
			// persona_settings' description no longer lists them: the refusal says which there are.
			t.Errorf("the refusal does not name the supported actions: %v", err)
		}
	}
	grant := standingRegistryGrant()
	grant.ID = "sa_existing"
	grant.GrantedAt = time.Now()
	before := StandingAuthorizations{Revision: 1, Authorizations: []StandingAuthorization{grant}}
	grant.Actions = []string{"merge", "deploy-production"}
	if _, err := prepareStandingChange(before, StandingAuthorizations{Revision: 1, Authorizations: []StandingAuthorization{grant}}, time.Now()); err == nil {
		t.Fatal("existing grant silently expanded")
	}
}
func TestGoldenStandingAuthorizationSettingsDescription(t *testing.T) {
	golden(t, "standing_authorizations.settings_description", prompts.Tool("persona_settings").Description)
}

func TestStandingAuthorizationsDirectApplyInMainAndRefusedElsewhere(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	s := newServiceOn(t, f, &standingTestStore{})
	if _, err := s.updateSettings(ctx, func(v *Settings) error {
		v.MachineID = "server"
		v.Main = "main-conv"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	payload := StandingAuthorizations{Authorizations: []StandingAuthorization{standingRegistryGrant()}}
	args, _ := json.Marshal(map[string]any{
		"action": "set",
		"key":    standingAuthorizationsKey,
		"value":  payload,
	})
	// Non-main conversation is still refused.
	refused := s.Tool(ctx, ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "other-conv", Arguments: args})
	if !refused.IsError || !strings.Contains(resultText(refused), "main conversation") || len(s.pendingQuestions()) != 0 {
		t.Fatalf("non-main standing authorizations: %+v (pending=%d)", refused, len(s.pendingQuestions()))
	}
	// Main conversation applies directly without an approval card.
	applied := s.Tool(ctx, ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "main-conv", Arguments: args})
	if applied.IsError || len(s.pendingQuestions()) != 0 {
		t.Fatalf("main standing authorizations: %+v (pending=%d)", applied, len(s.pendingQuestions()))
	}
	if text := resultText(applied); !strings.Contains(text, "/code/example") || !strings.Contains(text, `"revision":1`) {
		t.Fatalf("main standing authorizations output = %q", text)
	}
	got, err := s.standingAuthorizations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Authorizations) != 1 || got.Authorizations[0].Directory != "/code/example" {
		t.Fatalf("stored standing authorizations = %+v", got)
	}
}

// The main conversation keeps its settings after assistant.machine moved: it counts on the computer it runs on, and the
// same conversation ID from the computer new conversations start on does not.
func TestStandingAuthorizationsFollowTheComputerTheMainConversationRunsOn(t *testing.T) {
	ctx := context.Background()
	s := newServiceOn(t, newFakeHub().withMachine(), &standingTestStore{})
	setSettings(t, s, func(v *Settings) { v.MachineID, v.MainMachineID, v.Main = "laptop", "server", "main-conv" })
	args, _ := json.Marshal(map[string]any{
		"action": "set",
		"key":    standingAuthorizationsKey,
		"value":  StandingAuthorizations{Authorizations: []StandingAuthorization{standingRegistryGrant()}},
	})
	for machine, refused := range map[string]bool{"laptop": true, "server": false} {
		got := s.Tool(ctx, ToolCall{Name: "persona_settings", MachineID: machine, SessionID: "main-conv", Arguments: args})
		if got.IsError != refused {
			t.Errorf("from %s: refused = %v, want %v (%s)", machine, got.IsError, refused, resultText(got))
		}
	}
}

// A send grant the removed channel outbox stored named an adapter instead of a computer: read back, it grants nothing
// and is not listed, and the grant beside it stays.
func TestAStoredChannelSendGrantIsDropped(t *testing.T) {
	ctx := context.Background()
	st := &standingTestStore{values: map[string][]byte{standingAuthorizationsKey: []byte(`{"revision":3,"authorizations":[
		{"id":"sa_channel","machine_id":"","directory":"","actions":["send"],"conditions":[],"quote":"Send the CI results.","source":"chat","channel_scope":{"adapter_id":"team-bot"}},
		{"id":"sa_dir","machine_id":"box","directory":"/code/example","actions":["merge"],"conditions":[],"quote":"Merge it.","source":"chat"}]}`)}}
	s := newServiceOn(t, newFakeHub().withMachine(), st)
	got, err := s.standingAuthorizations(ctx)
	if err != nil || got.Revision != 3 || len(got.Authorizations) != 1 || got.Authorizations[0].ID != "sa_dir" {
		t.Fatalf("standing authorizations = %+v, %v", got, err)
	}
}

// standingTestStore has the same revision-checked replacement semantics as
// db.CompareSetting.
type standingTestStore struct {
	memStore
	noPlans
	mu     sync.Mutex
	values map[string][]byte
}

func (st *standingTestStore) Setting(_ context.Context, key string, out any) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	raw, ok := st.values[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (st *standingTestStore) PutSetting(_ context.Context, key string, value any) error {
	raw, err := pgjson.Marshal(value)
	if err != nil {
		return err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.values == nil {
		st.values = map[string][]byte{}
	}
	st.values[key] = raw
	return nil
}

func (st *standingTestStore) CompareSetting(_ context.Context, key string, revision int64, value any) (bool, error) {
	raw, err := pgjson.Marshal(value)
	if err != nil {
		return false, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	var current struct {
		Revision int64 `json:"revision"`
	}
	if len(st.values[key]) > 0 {
		if err := json.Unmarshal(st.values[key], &current); err != nil {
			return false, err
		}
	}
	if current.Revision != revision {
		return false, nil
	}
	if st.values == nil {
		st.values = map[string][]byte{}
	}
	st.values[key] = raw
	return true, nil
}
