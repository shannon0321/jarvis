package harnesspolicy

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A row or launcher resolves to one engine: exactly one is the unnamed engine, a source kind and an app's launcher
// source belong to at most one, and a source whose sends queue natively is one of that engine's own.
func TestEngineHarnessDeclarationsResolveToOneEngine(t *testing.T) {
	t.Parallel()
	unnamed := 0
	sources, apps := map[string]string{}, map[string]string{}
	for _, e := range engines {
		h := e.Harness
		if h.Unnamed {
			unnamed++
		}
		for _, source := range h.Sources {
			if source == "" || source == proto.SourceRuntime || sources[source] != "" {
				t.Errorf("%s: source kind %q is not its own", e.ID, source)
			}
			sources[source] = e.ID
			if got, ok := EngineOfSource(source); !ok || got.ID != e.ID {
				t.Errorf("EngineOfSource(%q) = %q, want %q", source, got.ID, e.ID)
			}
		}
		for _, source := range h.QueueSources {
			if !slices.Contains(h.Sources, source) {
				t.Errorf("%s: queue source %q is not one of its sources", e.ID, source)
			}
		}
		if app := h.AppLauncherSource; app != "" {
			if apps[app] != "" || !AppLauncherSource(app) {
				t.Errorf("%s: app launcher source %q", e.ID, app)
			}
			apps[app] = e.ID
		}
		if h.LauncherSendWhileBusy != "" && h.LauncherSendWhileBusy != proto.SendWhileBusyNativeQueue {
			t.Errorf("%s: launcher send while busy %q", e.ID, h.LauncherSendWhileBusy)
		}
	}
	if e, ok := UnnamedEngine(); unnamed != 1 || !ok || !e.Harness.Unnamed {
		t.Fatalf("%d unnamed engines", unnamed)
	}
	if _, ok := EngineOfSource(""); ok || AppLauncherSource("") {
		t.Fatal("an empty source names an engine")
	}
}

// An engine without an effort list of its own offers the standard levels; either way the caller gets a copy.
func TestEngineEffortLevelsAreCopies(t *testing.T) {
	t.Parallel()
	for _, e := range engines {
		want := e.Efforts
		if want == nil {
			want = proto.EffortLevels
		}
		got := e.EffortLevels()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: efforts %v, want %v", e.ID, got, want)
		}
		got[0] = "changed"
		if want[0] == "changed" {
			t.Fatalf("%s: EffortLevels aliases the declaration", e.ID)
		}
	}
}
