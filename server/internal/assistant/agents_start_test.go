package assistant

import (
	"context"
	"errors"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestDefaultTabName(t *testing.T) {
	for _, n := range []string{"", "persona", "persona-3", "1", "12", "agent-4"} {
		if !defaultTabName.MatchString(n) {
			t.Errorf("%q should count as nobody's choice", n)
		}
	}
	for _, n := range []string{"leader", "leader-kiro", "ai-person-kiro", "persona-app", "agent"} {
		if defaultTabName.MatchString(n) {
			t.Errorf("%q was chosen by someone", n)
		}
	}
}

// agents.start_params: what a new Agent runs on is Model Settings › Agents (with what the app picked over it);
// a resume keeps what it runs on; a refusal is the app's to see; no model tab naming is invoked.
func TestAgentStartParams(t *testing.T) {
	f := newFakeHub()
	s := newTestService(t, f)
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.agents-l"})
	ctx := context.Background()
	p, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{"cwd": "/code", "launcher": ""},
		NameFrom: "修登录"})
	if err != nil || p["launcher"] != "agents-l" || p["tab_name"] != nil || p["cwd"] != "/code" {
		t.Fatalf("new: %v %v", p, err)
	}
	p, _ = s.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{"launcher": "mine", "tab_name": "kept"},
		NameFrom: "修登录"})
	if p["launcher"] != "mine" || p["tab_name"] != "kept" {
		t.Fatalf("picked: %v", p)
	}
	p, _ = s.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{"resume_session_id": "old"}})
	if p["launcher"] != nil || p["tab_name"] != nil || len(f.tabAsked) != 0 {
		t.Fatalf("resume: %v (tab names asked %d)", p, len(f.tabAsked))
	}
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.other-l"})
	// A configuration that cannot run: Agents on a direct API connection that speaks Responses (a Messages one starts
	// Claude on its gateway, #2455).
	s2 := newTestService(t, newFakeHub())
	if err := s2.putSetting(ctx, launchersManagedKey, []storedLauncher{{ManagedLauncher: proto.ManagedLauncher{Name: "direct", Kind: "api",
		API: "responses", BaseURL: "https://api.example.com", Model: "m"}}}); err != nil {
		t.Fatal(err)
	}
	setModel(t, s2, "agent.new", ModelBinding{Provider: "launcher.direct"})
	if _, err := s2.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{}}); err == nil {
		t.Fatal("a configuration that cannot run was taken")
	} else if re := (*rpc.Error)(nil); !errors.As(err, &re) || re.Code != CodeBadRequest {
		t.Fatalf("not the app's to see: %v", err)
	}

	// agents.resume_params: Model Settings › Agents' launcher and model only; none when it cannot say.
	p, _ = s.AgentResumeParams(ctx, AgentResumeParams{MachineID: "box", SessionID: "gone-1", Params: map[string]any{}})
	if p["launcher"] != "other-l" || p["text"] != nil {
		t.Fatalf("resume params: %v", p)
	}
	p, err = s2.AgentResumeParams(ctx, AgentResumeParams{MachineID: "box", SessionID: "gone-1", Params: map[string]any{"text": "hi"}})
	if err != nil || len(p) != 1 || p["text"] != "hi" {
		t.Fatalf("resume params without a configuration: %v %v", p, err)
	}
}

func TestAgentStartParamsResolvesAgyType(t *testing.T) {
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "agy-wrapper", Agent: "agy", Source: "zshrc"}}
	s := newTestService(t, f)
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.agy-wrapper"})
	got, err := s.AgentStartParams(t.Context(), AgentStartParams{MachineID: "server", Params: map[string]any{"async": true}})
	if err != nil || got["launcher"] != "agy-wrapper" || got["agent_type"] != "agy" {
		t.Fatalf("resolved start params = %v, %v", got, err)
	}
}

func TestAgentStartParamsExplicitLauncherDefaultEffort(t *testing.T) {
	s := newTestService(t, newFakeHub())
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.agy", Model: "configured-model", Effort: "xhigh"})
	for _, tc := range []struct {
		name       string
		params     map[string]any
		wantEffort string
	}{
		{"follow model settings", map[string]any{}, "xhigh"},
		{"existing explicit launcher", map[string]any{"launcher": "agy"}, "xhigh"},
		{"explicit launcher default", map[string]any{"launcher": "agy", "launcher_default_effort": true}, ""},
		{"explicit effort wins", map[string]any{"launcher": "agy", "launcher_default_effort": true, "effort": "low"}, "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.AgentStartParams(t.Context(), AgentStartParams{Params: tc.params})
			effort, _ := got["effort"].(string)
			if err != nil || got["launcher"] != "agy" || got["model"] != "configured-model" ||
				effort != tc.wantEffort || got["launcher_default_effort"] != nil {
				t.Fatalf("start params = %v, %v, want effort %q", got, err, tc.wantEffort)
			}
		})
	}
}

// A start in plan mode records the mode that follows its plan (#3784); any other start is left as it is.
func TestSetPlanThen(t *testing.T) {
	s := newTestService(t, newFakeHub())
	ctx := context.Background()
	plan := map[string]any{"permission_mode": "plan"}
	s.setPlanThen(ctx, "box", plan)
	if then, _ := plan["plan_then"].(string); then != proto.ModeBypass || then == "" || then == "plan" {
		t.Fatalf("plan_then = %q, want the writable default %q", then, proto.ModeBypass)
	}
	own := map[string]any{"permission_mode": "plan", "plan_then": "acceptEdits"}
	s.setPlanThen(ctx, "box", own)
	if own["plan_then"] != "acceptEdits" {
		t.Fatalf("a start's own plan_then was replaced: %v", own["plan_then"])
	}
	for _, mode := range []string{"", "default", "bypassPermissions"} {
		p := map[string]any{"permission_mode": mode}
		s.setPlanThen(ctx, "box", p)
		if _, set := p["plan_then"]; set {
			t.Fatalf("mode %q got a plan_then", mode)
		}
	}
}

func TestNoEffortCatalogModelSkipsDefaultEffortButKeepsExplicitEffort(t *testing.T) {
	s := newTestService(t, newFakeHub())
	ctx := context.Background()
	if err := s.putSetting(ctx, launchersManagedKey, []storedLauncher{{ManagedLauncher: proto.ManagedLauncher{
		Name: "wrapped", Agent: "claude", BaseURL: "https://gateway.example.com", Model: "sonnet", CatalogOnly: true,
		Models: []proto.ProviderModel{
			{ID: "sonnet", Efforts: []string{"high"}},
			{ID: "no-effort-model", NoEffort: true},
		},
	}}}); err != nil {
		t.Fatal(err)
	}
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.wrapped", Model: "sonnet", Effort: "high"})

	// Default effort from agent.new is omitted when starting a no_effort=true model on the same launcher.
	got, err := s.AgentStartParams(ctx, AgentStartParams{Params: map[string]any{"launcher": "wrapped", "model": "no-effort-model"}})
	if err != nil {
		t.Fatalf("AgentStartParams(no-effort-model): %v", err)
	}
	if effort, _ := got["effort"].(string); effort != "" {
		t.Fatalf("default effort leaked onto no_effort model: %q", effort)
	}
	// Explicit effort from caller is preserved so the runtime can return a clear invalid_effort error.
	gotExplicit, err := s.AgentStartParams(ctx, AgentStartParams{Params: map[string]any{"launcher": "wrapped", "model": "no-effort-model", "effort": "high"}})
	if err != nil || gotExplicit["effort"] != "high" {
		t.Fatalf("explicit effort was altered: %v, %v", gotExplicit, err)
	}
	// Start defaults policy effort is also skipped for a no_effort=true model, while still applied to a model that supports it.
	taskNoEffort := &PlanTask{Launcher: "wrapped", Model: "no-effort-model"}
	paramsNoEffort := map[string]any{}
	s.applyStartExtras(ctx, taskNoEffort, startPick{}, StartDefaults{Effort: "high"}, "claude", paramsNoEffort, "")
	if paramsNoEffort["effort"] != nil || taskNoEffort.Effort != "" {
		t.Fatalf("start defaults injected effort onto no_effort model: params=%v task=%q", paramsNoEffort, taskNoEffort.Effort)
	}
	taskWithEffort := &PlanTask{Launcher: "wrapped", Model: "sonnet"}
	paramsWithEffort := map[string]any{}
	s.applyStartExtras(ctx, taskWithEffort, startPick{}, StartDefaults{Effort: "high"}, "claude", paramsWithEffort, "")
	if paramsWithEffort["effort"] != "high" || taskWithEffort.Effort != "high" {
		t.Fatalf("start defaults did not inject effort onto supported model: params=%v task=%q", paramsWithEffort, taskWithEffort.Effort)
	}
}
