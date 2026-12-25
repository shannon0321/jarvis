package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestModelTierSpeedSummaryKeepsStandardModel11141(t *testing.T) {
	got := (ModelTier{Launcher: "codex", Model: "standard", Speed: "fast"}).Summary()
	if !strings.Contains(got, "standard") || !strings.Contains(got, "fast") {
		t.Fatalf("tier summary dropped a model named standard: %q", got)
	}
}

func TestModelTierSpeedSettingRoundTrip11141(t *testing.T) {
	for _, speed := range []string{"", "standard", "fast", "ultrafast"} {
		tiers := map[string]ModelTier{"standard": speedTier11141(t, ModelTier{Launcher: "codex", Model: "gpt-tier"}, speed)}
		if err := settings.CheckTiers(tiers); err != nil {
			t.Errorf("valid speed %q: %v", speed, err)
		}
	}
	if tiers := map[string]ModelTier{"standard": speedTier11141(t, ModelTier{Launcher: "codex"}, "ludicrous")}; settings.CheckTiers(tiers) == nil {
		t.Error("an invalid preset speed passed validation")
	}

	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}, {Name: "claude", Agent: "claude"}}
	s := newTestService(t, f)
	putTierProfiles(t, s, "economy", map[string]ModelTier{"standard": {Launcher: "codex", Model: "gpt-tier"}}, nil)
	call := ToolCall{MachineID: "server", SessionID: "c1", Name: "persona_settings",
		Arguments: json.RawMessage(`{"action":"set","key":"model_profiles.tiers","value":{"tier":"standard","speed":"fast","profiles":["economy"]}}`)}
	out := runSpeedTool11141(t, s, f, call, true)
	if out.result.IsError {
		t.Fatalf("persona_settings refused a valid speed: %+v", out.result)
	}
	if out.card != nil || len(out.result.Content) == 0 || !strings.Contains(out.result.Content[0].Text, "fast") {
		t.Fatalf("direct tier change unexpected card=%+v result=%+v", out.card, out.result)
	}
	var saved struct {
		Profiles []struct {
			ID    string `json:"id"`
			Tiers map[string]struct {
				Speed string `json:"speed"`
			} `json:"tiers"`
		} `json:"profiles"`
	}
	if ok, err := s.store().Setting(context.Background(), models.ProfilesKey, &saved); err != nil || !ok {
		t.Fatalf("read saved tiers: ok %v err %v", ok, err)
	}
	if len(saved.Profiles) == 0 || saved.Profiles[0].Tiers["standard"].Speed != "fast" {
		t.Fatalf("speed did not persist through persona_settings: %+v", saved)
	}
	got := s.Tool(context.Background(), ToolCall{MachineID: "server", SessionID: "c1", Name: "persona_settings",
		Arguments: json.RawMessage(`{"action":"get","key":"model_profiles.tiers"}`)})
	if got.IsError || len(got.Content) != 1 || !strings.Contains(got.Content[0].Text, "fast") {
		t.Fatalf("persona_settings get omitted speed: %+v", got)
	}
}

func TestModelTierSpeedRefusedBeforeTierApproval11141(t *testing.T) {
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}}
	s := newTestService(t, f)
	putTierProfiles(t, s, "economy", map[string]ModelTier{"standard": {Launcher: "codex"}}, nil)
	out := runSpeedTool11141(t, s, f, ToolCall{MachineID: "server", SessionID: "c1", Name: "persona_settings",
		Arguments: json.RawMessage(`{"action":"set","key":"model_profiles.tiers","value":{"tier":"standard","speed":"ludicrous"}}`)}, false)
	if !out.result.IsError || out.card != nil || len(startsOf(f)) != 0 {
		t.Fatalf("invalid speed reached approval: %+v card %+v", out.result, out.card)
	}
}
