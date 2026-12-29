package codex

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestContextPolicyCodexThreadsAndEventOrder(t *testing.T) {
	var events ContextEvents
	if !events.Accept("turn", "", "turn", 450000) || !events.Boundary("turn", "turn", "compact-1") {
		t.Fatal("first native checkpoint did not advance")
	}
	if events.Boundary("turn", "turn", "") || events.Accept("turn", "", "turn", 450000) {
		t.Fatal("duplicate boundary or late token usage advanced the cycle")
	}
	if !events.Accept("turn", "", "turn", 470000) || !events.Boundary("turn", "turn", "") ||
		events.Boundary("turn", "turn", "compact-2") || events.Accept("turn", "", "old", 480000) ||
		!events.Accept("turn", "", "turn", 490000) {
		t.Fatal("second native checkpoint lost its ordering")
	}
	config, err := ThreadContextConfig(nil, "xhigh")
	next, nextErr := ThreadContextConfig(nil, "")
	if err != nil || nextErr != nil || !maps.Equal(config, map[string]any{"model_reasoning_effort": "xhigh"}) || len(next) != 0 {
		t.Fatalf("thread-local config leaked: %v, %v, %v, %v", config, next, err, nextErr)
	}
}

func TestContextPolicyCodexDefaultAndBoundThreadsReadTheirOwnLimits(t *testing.T) {
	home := t.TempDir()
	const cache = `{"client_version":"0.177.3","models":[{"slug":"fixture","context_window":500000,"max_context_window":872000,"effective_context_window_percent":95}]}`
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(cache), 0600); err != nil {
		t.Fatal(err)
	}
	native := ThreadContextSource{Home: home, UserAgent: "fixture/0.177.3"}
	read := func(_ context.Context, method string, params, out any) error {
		if method != "config/read" || params.(map[string]any)["cwd"] != "/fixture" {
			t.Fatalf("context read: %s %v", method, params)
		}
		return json.Unmarshal([]byte(`{"config":{"model_context_window":400000,"model_auto_compact_token_limit":200000}}`), out)
	}
	capability := native.models("")["fixture"].ContextCapability(native.version())
	if capability == nil || capability.DefaultWindowTokens != 500000 || capability.Window.Max != 872000 ||
		capability.UsablePercent != 95 || capability.AutoCompactPercent != 90 {
		t.Fatalf("native cache: %+v", capability)
	}
	request := proto.ContextPolicy{ContextWindowTokens: new(600000), AutoCompactTokens: new(480000)}
	binding, err := contextpolicy.Bind("fixture", "fixture", "", "r1", capability, nil, contextpolicy.Layer{Policy: &request})
	if err != nil {
		t.Fatal(err)
	}
	override, err := ThreadContextConfig(binding, "")
	if err != nil {
		t.Fatal(err)
	}
	defaultThread := native.ReadThreadContext(t.Context(), read, "/fixture", nil)
	boundThread := native.ReadThreadContext(t.Context(), read, "/fixture", override)
	for _, tc := range []struct {
		name                 string
		state                ThreadContext
		binding              *proto.LaunchBinding
		usable, selected, at int64
		want                 string
	}{
		{"default", defaultThread, nil, 380000, 400000, 200000, contextpolicy.Effective},
		{"explicit", boundThread, binding, 570000, 600000, 480000, contextpolicy.Effective},
		{"unexpected clamp", boundThread, binding, 380000, 0, 0, contextpolicy.Mismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := proto.Session{Model: "fixture"}
			tc.state.Start(&row, tc.name, tc.binding)
			window := int64(*tc.state.config.Window)
			if got := contextpolicy.Project(row); got.ContextWindow != window || got.LimitTokens != 0 || got.UsedTokens != nil || got.State != contextpolicy.AwaitingConfirmation {
				t.Fatalf("idle thread before token usage = %+v", got)
			}
			usage := proto.ContextTelemetry{UsedTokens: proto.Int64(150000), ContextWindow: tc.usable}
			sample := ContextSample(row, usage, tc.state)
			if sample.UsableWindowTokens != tc.usable || sample.SelectedWindowTokens != tc.selected || sample.AutoCompactAtTokens != tc.at {
				t.Fatalf("native sample = %+v", sample)
			}
			harness.ObserveContext(&row, harness.ContextPositionOf(row), sample)
			if report := contextpolicy.Project(row); report.State != tc.want {
				t.Fatalf("projected state = %q, want %q (%+v)", report.State, tc.want, report)
			}
			defaultThread.Start(&row, tc.name, nil)
			if got := contextpolicy.Project(row); got.ContextWindow != 400000 || got.LimitTokens != 0 || got.UsedTokens != nil {
				t.Fatalf("resumed thread retained the previous reading = %+v", got)
			}
		})
	}
}
