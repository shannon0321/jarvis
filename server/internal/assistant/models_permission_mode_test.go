package assistant

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestModelBindingPermissionModeEditInheritAndValidate(t *testing.T) {
	s, f, _ := modelService(t)
	f.mu.Lock()
	f.hello.Models.AI.API = "messages"
	f.hello.Models.AI.BaseURL = "https://api.example.invalid"
	f.hello.Models.AI.Model = "legacy-model"
	f.zshrc = map[string][]proto.Launcher{
		"server": {
			{Name: "claude", Agent: "claude", Source: "zshrc"},
			{Name: "codex", Agent: "codex", Source: "zshrc"},
			{Name: "agy", Agent: "agy", Source: "agy", Assistant: true},
			{Name: "grok", Agent: "paseo", Source: "zshrc", PermissionModes: proto.PermissionModeSetOf("default", "bypassPermissions")},
		},
	}
	f.mu.Unlock()
	putLaunchers(t, s, apiProvider(t, s, "direct", "messages"), storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "cc-alt", Model: "alt-model"}})

	// Launcher purposes expose permission_mode; direct API purposes do not.
	for _, id := range []string{"assistant", "agent.new", purposeMain, purposeLarkAgent} {
		p := purposeOf(t, s, id)
		if !slices.Contains(p.Fields, "permission_mode") {
			t.Fatalf("launcher purpose %s missing permission_mode in fields: %v", id, p.Fields)
		}
	}
	for _, id := range []string{"kb"} {
		p := purposeOf(t, s, id)
		if slices.Contains(p.Fields, "permission_mode") {
			t.Fatalf("API purpose %s unexpectedly exposes permission_mode in fields: %v", id, p.Fields)
		}
		if w := modelRequest(s, http.MethodPatch, id, `{"revision":0,"permission_mode":"acceptEdits"}`); w.Code != http.StatusBadRequest {
			t.Fatalf("API purpose %s accepted permission_mode: %d %s", id, w.Code, w.Body.String())
		}
	}

	// Setting permission_mode on assistant is inherited by assistant.main and does not alter fingerprint.
	fpBefore := fingerprintOf(t, s, "assistant")
	if w := modelRequest(s, http.MethodPatch, "assistant", `{"revision":0,"permission_mode":"acceptEdits"}`); w.Code != http.StatusOK {
		t.Fatalf("save assistant permission_mode: %d %s", w.Code, w.Body.String())
	}
	if fpAfter := fingerprintOf(t, s, "assistant"); fpAfter != fpBefore {
		t.Fatalf("permission_mode changed fingerprint: before=%q after=%q", fpBefore, fpAfter)
	}
	if p := purposeOf(t, s, purposeMain); p.Effective.PermissionMode != "acceptEdits" || p.Override.PermissionMode != "" {
		t.Fatalf("supervisor did not inherit assistant permission_mode: %+v", p)
	}

	// Child override wins over parent; changing provider resets permission_mode; null restores inheritance.
	if w := modelRequest(s, http.MethodPatch, purposeMain, `{"revision":0,"permission_mode":"plan"}`); w.Code != http.StatusOK {
		t.Fatalf("save Main chat permission_mode: %d %s", w.Code, w.Body.String())
	}
	if p := purposeOf(t, s, purposeMain); p.Effective.PermissionMode != "plan" || p.Override.PermissionMode != "plan" {
		t.Fatalf("Main chat override: %+v", p)
	}
	if w := modelRequest(s, http.MethodPatch, purposeMain, `{"revision":1,"provider":"launcher.cc-alt"}`); w.Code != http.StatusOK {
		t.Fatalf("change Main chat provider: %d %s", w.Code, w.Body.String())
	}
	if p := purposeOf(t, s, purposeMain); p.Effective.PermissionMode != "" || p.Override.PermissionMode != "" {
		t.Fatalf("changing provider did not reset permission_mode: %+v", p)
	}
	if w := modelRequest(s, http.MethodPatch, purposeMain, `{"revision":2,"provider":null,"permission_mode":null}`); w.Code != http.StatusOK {
		t.Fatalf("reset Main chat: %d %s", w.Code, w.Body.String())
	}
	if p := purposeOf(t, s, purposeMain); p.Effective.PermissionMode != "acceptEdits" {
		t.Fatalf("reset Main chat did not re-inherit permission_mode: %+v", p)
	}

	// Capability validation across claude, codex, agy and a restricted runtime provider.
	if w := modelRequest(s, http.MethodPatch, "agent.new", `{"revision":0,"permission_mode":"yolo"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid permission_mode accepted: %d %s", w.Code, w.Body.String())
	}
	if w := modelRequest(s, http.MethodPatch, "agent.new", `{"revision":0,"provider":"launcher.grok","permission_mode":"plan"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("restricted runtime provider accepted unsupported mode: %d %s", w.Code, w.Body.String())
	}
	if w := modelRequest(s, http.MethodPatch, "agent.new", `{"revision":0,"provider":"launcher.grok","permission_mode":"bypassPermissions"}`); w.Code != http.StatusOK {
		t.Fatalf("restricted runtime provider rejected supported mode: %d %s", w.Code, w.Body.String())
	}
	rev := purposeOf(t, s, "agent.new").Revision
	for _, tc := range []struct{ provider, mode string }{
		{"launcher.codex", "acceptEdits"},
		{"launcher.agy", "auto"},
		{"launcher.claude", "plan"},
	} {
		body := `{"revision":` + string(rune('0'+rev)) + `,"provider":"` + tc.provider + `","permission_mode":"` + tc.mode + `"}`
		if w := modelRequest(s, http.MethodPatch, "agent.new", body); w.Code != http.StatusOK {
			t.Fatalf("%s/%s rejected: %d %s", tc.provider, tc.mode, w.Code, w.Body.String())
		}
		rev++
	}
}

func TestPermissionModeLaunchPropagationAndPrecedence(t *testing.T) {
	ctx := context.Background()

	// 1. AgentStartParams (New Agent): explicit > tier > agent.new > CLI default.
	t.Run("AgentStartParams precedence and capability filtering", func(t *testing.T) {
		s, f := newQuietServiceOn(t, &memStore{})
		f.launcherList = []proto.Launcher{
			{Name: "claude", Agent: "claude"},
			{Name: "codex", Agent: "codex"},
			{Name: "agy", Agent: "agy"},
		}
		setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.claude", PermissionMode: "acceptEdits"})
		putTierProfiles(t, s, "performance", nil, map[string]ModelTier{
			"guarded":  {Launcher: "claude", PermissionMode: "plan"},
			"agy-auto": {Launcher: "agy", PermissionMode: "auto"},
		})

		// Inherits agent.new permission_mode
		got, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{}})
		if err != nil || got["permission_mode"] != "acceptEdits" {
			t.Fatalf("agent.new default: %v err=%v", got, err)
		}
		// Tier overrides agent.new
		got, err = s.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{"tier": "guarded"}})
		if err != nil || got["permission_mode"] != "plan" {
			t.Fatalf("tier override: %v err=%v", got, err)
		}
		// Explicit caller overrides tier
		got, err = s.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{"tier": "guarded", "permission_mode": "default"}})
		if err != nil || got["permission_mode"] != "default" {
			t.Fatalf("explicit override: %v err=%v", got, err)
		}
		// AGY tier propagates permission_mode
		got, err = s.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{"tier": "agy-auto"}})
		if err != nil || got["permission_mode"] != "auto" || got["agent_type"] != "agy" {
			t.Fatalf("agy tier: %v err=%v", got, err)
		}
	})

	// 3. task_plan & startTaskAgent: honors precedence.
	t.Run("task dispatch honors precedence", func(t *testing.T) {
		s, f := profiledTaskService(t, "codex")
		f.launcherList = []proto.Launcher{
			{Name: "claude", Agent: "claude"},
			{Name: "codex", Agent: "codex"},
			{Name: "agy", Agent: "agy"},
		}
		setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.claude", PermissionMode: "acceptEdits"})
		putTierProfiles(t, s, "performance", nil, map[string]ModelTier{
			"codex-bypass": {Launcher: "codex", PermissionMode: "bypassPermissions"},
			"agy-auto":     {Launcher: "agy", PermissionMode: "auto"},
		})

		// Writable task on Claude inherits agent.new permission_mode
		wTask := inspectTestTask("")
		if _, _, err := s.startTaskAgent(ctx, &wTask, false); err != nil {
			t.Fatal(err)
		}
		if got := f.starts[len(f.starts)-1]["permission_mode"]; got != "acceptEdits" {
			t.Fatalf("writable claude task got %v, want acceptEdits", got)
		}

		// Writable task on AGY tier propagates auto
		agyTask := inspectTestTask("")
		agyTask.Tier = "agy-auto"
		if _, _, err := s.startTaskAgent(ctx, &agyTask, false); err != nil {
			t.Fatal(err)
		}
		if got := f.starts[len(f.starts)-1]["permission_mode"]; got != "auto" {
			t.Fatalf("writable agy task got %v, want auto", got)
		}

	})

	// 4. Headless assistant, supervisor, lark.agent, and scheduled task
	t.Run("headless purposes and safety boundaries", func(t *testing.T) {
		s, f, _ := modelService(t)
		setModel(t, s, "assistant", ModelBinding{Provider: "launcher.claude", PermissionMode: "acceptEdits"})
		setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.claude", PermissionMode: "auto"})

		// Main chat inherits assistant permission_mode
		sess, err := s.startOn(ctx, "server", StartParams{Text: "hi"}, true)
		if err != nil {
			t.Fatal(err)
		}
		if sess.PermissionMode != "acceptEdits" || f.sends[len(f.sends)-1]["permission_mode"] != "acceptEdits" {
			t.Fatalf("assistant start mode: sess=%q send=%v", sess.PermissionMode, f.sends[len(f.sends)-1])
		}

		// Explicit caller mode beats purpose binding
		sess, err = s.startOn(ctx, "server", StartParams{Text: "hi", PermissionMode: "plan"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if sess.PermissionMode != "plan" || f.sends[len(f.sends)-1]["permission_mode"] != "plan" {
			t.Fatalf("explicit startOn mode: sess=%q send=%v", sess.PermissionMode, f.sends[len(f.sends)-1])
		}

		// Lark /agent inherits agent.new permission_mode
		sess, err = s.startOn(ctx, "server", StartParams{Text: "slash", Purpose: purposeLarkAgent}, false)
		if err != nil {
			t.Fatal(err)
		}
		if sess.PermissionMode != "auto" || f.sends[len(f.sends)-1]["permission_mode"] != "auto" {
			t.Fatalf("lark.agent start mode: sess=%q send=%v", sess.PermissionMode, f.sends[len(f.sends)-1])
		}

		// Guest conversation MUST never inherit or receive a non-empty permission_mode
		sess, err = s.startOn(ctx, "server", StartParams{Text: "room", GuestTools: []string{"foo"}}, false)
		if err != nil {
			t.Fatal(err)
		}
		if gotMode, _ := f.sends[len(f.sends)-1]["permission_mode"].(string); sess.PermissionMode != "" || gotMode != "" {
			t.Fatalf("guest session received permission_mode: sess=%q send=%v", sess.PermissionMode, f.sends[len(f.sends)-1])
		}

		// Scheduled task inherits assistant permission_mode unless task explicitly sets PermissionMode
		ex, err := s.taskExecution(ctx, schedule.Task{ID: "t1"}, false, ModelBinding{Provider: "launcher.claude", PermissionMode: "acceptEdits"})
		if err != nil || ex.PermissionMode != "acceptEdits" {
			t.Fatalf("scheduled task inherited mode: %+v err=%v", ex, err)
		}
		exExplicit, err := s.taskExecution(ctx, schedule.Task{ID: "t1", PermissionMode: "plan"}, false, ModelBinding{Provider: "launcher.claude", PermissionMode: "acceptEdits"})
		if err != nil || exExplicit.PermissionMode != "plan" {
			t.Fatalf("scheduled task explicit mode: %+v err=%v", exExplicit, err)
		}

		// sendOnPick with empty pick.Model must NOT inject assistant purpose's permission_mode into an existing conversation.
		if err := s.setModelPick(ctx, "conv-pick", &modelPick{MachineID: "server", Launcher: "claude"}); err != nil {
			t.Fatal(err)
		}
		pickParams := map[string]any{"session_id": "conv-pick", "text": "follow up"}
		if err := s.sendModel(ctx, "server", "conv-pick", pickParams, i18n.En); err != nil {
			t.Fatalf("sendModel on saved pick: %v", err)
		}
		if _, has := pickParams["permission_mode"]; has {
			t.Fatalf("sendOnPick injected permission_mode into existing chat: %v", pickParams)
		}
		pickExplicit := map[string]any{"session_id": "conv-pick", "text": "follow up", "permission_mode": "plan"}
		if err := s.sendModel(ctx, "server", "conv-pick", pickExplicit, i18n.En); err != nil {
			t.Fatalf("sendModel on saved pick with explicit mode: %v", err)
		}
		if pickExplicit["permission_mode"] != "plan" {
			t.Fatalf("sendOnPick clobbered explicit permission_mode: %v", pickExplicit)
		}
		_ = i18n.En
	})
}

func TestPermissionModePerMachineResolution(t *testing.T) {
	s, f, _ := modelService(t)
	ctx := context.Background()
	f.mu.Lock()
	f.sessions["mac"] = nil
	f.zshrc = map[string][]proto.Launcher{
		"server": {
			{Name: "grok", Agent: "paseo", Source: "paseo", Assistant: true, PermissionModes: proto.PermissionModeSetOf("default", "bypassPermissions")},
			{Name: "custom-cli", Agent: "paseo", Source: "zshrc", PermissionModes: proto.PermissionModeSetOf("default")},
		},
		"mac": {
			{Name: "grok", Agent: "paseo", Source: "paseo", Assistant: true, PermissionModes: proto.PermissionModeSetOf("default", "plan")},
			{Name: "custom-cli", Agent: "claude", Source: "zshrc"},
		},
	}
	f.mu.Unlock()

	unionGrok := &ModelProvider{
		ID:              "launcher.grok",
		Kind:            "launcher",
		Agent:           "paseo",
		PermissionModes: proto.PermissionModeSetOf("default", "bypassPermissions", "plan"),
	}
	if modes := s.permissionModesForLauncher(ctx, "server", "grok", unionGrok); slices.Contains(modes, "plan") || !slices.Contains(modes, "bypassPermissions") {
		t.Fatalf("server grok modes = %v, want only server's [default bypassPermissions]", modes)
	}
	if modes := s.permissionModesForLauncher(ctx, "mac", "grok", unionGrok); slices.Contains(modes, "bypassPermissions") || !slices.Contains(modes, "plan") {
		t.Fatalf("mac grok modes = %v, want only mac's [default plan]", modes)
	}

	unionCustom := &ModelProvider{ID: "launcher.custom-cli", Kind: "launcher", Agent: "claude"}
	if modes := s.permissionModesForLauncher(ctx, "server", "custom-cli", unionCustom); !slices.Equal(modes, []string{"default"}) {
		t.Fatalf("server custom-cli (runtime) modes = %v, want its own [default]", modes)
	}
	if modes := s.permissionModesForLauncher(ctx, "mac", "custom-cli", unionCustom); !slices.Contains(modes, "acceptEdits") {
		t.Fatalf("mac custom-cli (claude) modes = %v, want standard modes", modes)
	}

	// assistant is bound to "server": saving grok with mac-only "plan" must fail with 400, while server's "bypassPermissions" succeeds.
	if w := modelRequest(s, http.MethodPatch, "assistant", `{"revision":0,"provider":"launcher.grok","permission_mode":"plan"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("assistant on server accepted mac-only grok mode: %d %s", w.Code, w.Body.String())
	}
	if w := modelRequest(s, http.MethodPatch, "assistant", `{"revision":0,"provider":"launcher.grok","permission_mode":"bypassPermissions"}`); w.Code != http.StatusOK {
		t.Fatalf("assistant on server rejected server-supported grok mode: %d %s", w.Code, w.Body.String())
	}
}

func TestPermissionModeStaleCacheFallsBackToLiveTargetDiscovery(t *testing.T) {
	s, f, _ := modelService(t)
	ctx := context.Background()
	f.mu.Lock()
	f.sessions["mac"] = nil
	f.zshrc = map[string][]proto.Launcher{
		"server": {
			{Name: "claude", Source: "zshrc"},
		},
		"mac": {
			{Name: "newly-added", Agent: "claude", Source: "zshrc"},
			{Name: "fresh-grok", Agent: "paseo", Source: "paseo", Assistant: true, PermissionModes: proto.PermissionModeSetOf("default", "plan")},
		},
	}
	f.mu.Unlock()

	// Populate the hub's cached zshrc snapshot for both machines while "server" lacks the newly added launchers.
	_ = s.zshrcLaunchers(ctx, false)

	// Now the live "server" node advertises both launchers with different capabilities than "mac", plus a partial
	// hub.json override on "newly-added" (AgentType/Agent unset) that must still preserve the live runtime's modes.
	f.mu.Lock()
	f.zshrc["server"] = []proto.Launcher{
		{Name: "claude", Source: "zshrc"},
		{Name: "newly-added", Agent: "paseo", Source: "zshrc", PermissionModes: proto.PermissionModeSetOf("default", "plan")},
		{Name: "fresh-grok", Agent: "paseo", Source: "paseo", Assistant: true, PermissionModes: proto.PermissionModeSetOf("default", "bypassPermissions")},
	}
	f.hello.Models.Launchers = map[string][]proto.Launcher{
		"server": {
			{Name: "newly-added", Model: "custom-model"},
		},
	}
	f.mu.Unlock()

	unionNewlyAdded := &ModelProvider{ID: "launcher.newly-added", Kind: "launcher", Agent: "claude"}
	if modes := s.permissionModesForLauncher(ctx, "server", "newly-added", unionNewlyAdded); !slices.Equal(modes, []string{"default", "plan"}) {
		t.Fatalf("stale cache missed the live server runtime for newly-added: got %v, want [default plan]", modes)
	}

	unionFreshGrok := &ModelProvider{
		ID:              "launcher.fresh-grok",
		Kind:            "launcher",
		Agent:           "paseo",
		PermissionModes: proto.PermissionModeSetOf("default", "plan", "bypassPermissions"),
	}
	if modes := s.permissionModesForLauncher(ctx, "server", "fresh-grok", unionFreshGrok); slices.Contains(modes, "plan") || !slices.Contains(modes, "bypassPermissions") {
		t.Fatalf("stale cache fell back to cross-machine union for fresh-grok: got %v, want [default bypassPermissions]", modes)
	}

	if w := modelRequest(s, http.MethodPatch, "assistant", `{"revision":0,"provider":"launcher.fresh-grok","permission_mode":"plan"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("assistant on server accepted mac-only plan mode via stale cache: %d %s", w.Code, w.Body.String())
	}
	if w := modelRequest(s, http.MethodPatch, "assistant", `{"revision":0,"provider":"launcher.fresh-grok","permission_mode":"bypassPermissions"}`); w.Code != http.StatusOK {
		t.Fatalf("assistant on server rejected live bypassPermissions mode: %d %s", w.Code, w.Body.String())
	}
}

func TestTemplateTiersLeaveThePurposesPermissionModes(t *testing.T) {
	s, _, _ := modelService(t)
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.claude", PermissionMode: "bypassPermissions"})
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.claude", PermissionMode: "acceptEdits"})
	tiers, err := s.templateTiers(t.Context())
	if err != nil || len(tiers) != 2 {
		t.Fatalf("template tiers: %+v, %v", tiers, err)
	}
	if tiers["strong"].PermissionMode != "" || tiers["standard"].PermissionMode != "" {
		t.Fatalf("a permission mode leaked into the seeded tiers: %+v", tiers)
	}
}

func TestHeadlessStartDropsUnsupportedPerMachinePermissionMode(t *testing.T) {
	s, f, _ := modelService(t)
	ctx := context.Background()
	f.mu.Lock()
	f.sessions["mac"] = nil
	f.zshrc = map[string][]proto.Launcher{
		"mac": {
			{Name: "claude", Source: "zshrc"},
			{Name: "grok", Agent: "paseo", Source: "paseo", Assistant: true, PermissionModes: proto.PermissionModeSetOf("default", "plan", "bypassPermissions")},
		},
		"server": {
			{Name: "claude", Source: "zshrc"},
			{Name: "grok", Agent: "paseo", Source: "paseo", Assistant: true, PermissionModes: proto.PermissionModeSetOf("default", "bypassPermissions")},
		},
	}
	f.mu.Unlock()
	// agent.new is machine-agnostic so "plan" is valid via mac's advertised capabilities.
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.grok", PermissionMode: "plan"})

	// Headless start on server (where grok only supports default + bypassPermissions) must drop inherited "plan".
	if _, err := s.startOn(ctx, "server", StartParams{Text: "handle lark", Purpose: purposeLarkAgent}, false); err != nil {
		t.Fatalf("lark.agent startOn server: %v", err)
	}
	last := f.sends[len(f.sends)-1]
	if _, exists := last["permission_mode"]; exists {
		t.Fatalf("headless start forwarded unsupported per-machine mode: %v", last)
	}

	// Supported inherited mode on server is preserved.
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.grok", PermissionMode: "bypassPermissions"})
	if _, err := s.startOn(ctx, "server", StartParams{Text: "handle lark 2", Purpose: purposeLarkAgent}, false); err != nil {
		t.Fatalf("lark.agent supported startOn server: %v", err)
	}
	if got := f.sends[len(f.sends)-1]["permission_mode"]; got != "bypassPermissions" {
		t.Fatalf("headless start dropped supported per-machine mode: got %v, want bypassPermissions", got)
	}

	// Explicit caller override is preserved.
	if _, err := s.startOn(ctx, "server", StartParams{Text: "explicit", Purpose: purposeLarkAgent, PermissionMode: "plan"}, false); err != nil {
		t.Fatalf("lark.agent explicit startOn server: %v", err)
	}
	if got := f.sends[len(f.sends)-1]["permission_mode"]; got != "plan" {
		t.Fatalf("headless start dropped explicit caller permission_mode: got %v, want plan", got)
	}

}

func TestLauncherViewsMergeUnrestrictedPermissionModes(t *testing.T) {
	s, f, _ := modelService(t)
	ctx := context.Background()
	restricted := proto.PermissionModeSetOf("default", "bypassPermissions")

	// When any machine reports zero (unrestricted / older node), the cross-machine merged view stays unrestricted (0)
	// regardless of machine order.
	for _, tc := range []struct {
		name  string
		zshrc []zshrcLaunchers
	}{
		{
			name: "unrestricted first then restricted",
			zshrc: []zshrcLaunchers{
				{MachineID: "old-node", Launchers: []proto.Launcher{{Name: "grok", Agent: "paseo", Source: "zshrc"}}},
				{MachineID: "new-node", Launchers: []proto.Launcher{{Name: "grok", Agent: "paseo", Source: "zshrc", PermissionModes: restricted}}},
			},
		},
		{
			name: "restricted first then unrestricted",
			zshrc: []zshrcLaunchers{
				{MachineID: "new-node", Launchers: []proto.Launcher{{Name: "grok", Agent: "paseo", Source: "zshrc", PermissionModes: restricted}}},
				{MachineID: "old-node", Launchers: []proto.Launcher{{Name: "grok", Agent: "paseo", Source: "zshrc"}}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			views := s.launcherViewsFrom(ctx, tc.zshrc, nil)
			if len(views) != 1 || views[0].Name != "grok" {
				t.Fatalf("views = %+v", views)
			}
			if views[0].PermissionModes != 0 {
				t.Fatalf("merged PermissionModes = %v, want 0 (unrestricted)", views[0].PermissionModes.List())
			}
		})
	}

	// Machine-agnostic agent.new accepts a standard mode when one machine reports unrestricted (0).
	f.mu.Lock()
	f.sessions["mac"] = nil
	f.zshrc = map[string][]proto.Launcher{
		"server": {{Name: "grok", Agent: "paseo", Source: "zshrc", PermissionModes: restricted}},
		"mac":    {{Name: "grok", Agent: "paseo", Source: "zshrc"}},
	}
	f.mu.Unlock()
	if w := modelRequest(s, http.MethodPatch, "agent.new", `{"revision":0,"provider":"launcher.grok","permission_mode":"plan"}`); w.Code != http.StatusOK {
		t.Fatalf("agent.new rejected mode valid on unrestricted machine: %d %s", w.Code, w.Body.String())
	}

	// When every machine declares an explicit set, the merged view carries their union.
	unionViews := s.launcherViewsFrom(ctx, []zshrcLaunchers{
		{MachineID: "mac", Launchers: []proto.Launcher{{Name: "grok", Agent: "paseo", Source: "zshrc", PermissionModes: proto.PermissionModeSetOf("default", "plan")}}},
		{MachineID: "server", Launchers: []proto.Launcher{{Name: "grok", Agent: "paseo", Source: "zshrc", PermissionModes: proto.PermissionModeSetOf("default", "bypassPermissions")}}},
	}, nil)
	if len(unionViews) != 1 || unionViews[0].PermissionModes != proto.PermissionModeSetOf("default", "plan", "bypassPermissions") {
		t.Fatalf("explicit union = %+v", unionViews)
	}
}
