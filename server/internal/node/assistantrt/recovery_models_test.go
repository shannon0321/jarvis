package assistantrt

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A Codex launcher's list in the order of a recorded failure (#10277): the configured 1M model failed on a rate limit,
// and the next entries hold 131k (Codex counts 95% of it). The conversation's last request was 193,884 tokens.
func recordedFallbackList() (proto.LauncherModels, map[string]int) {
	list := proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{
		{ID: "native-default", Default: true},
		{ID: "earlier-1m"},
		{ID: "earlier-272k"},
		{ID: "big-1m"},
		{ID: "small-131k"},
		{ID: "small-131k-fast"},
		{ID: "wide-2m"},
		{ID: "wide-2m-reasoning"},
	}}
	windows := map[string]int{
		"native-default": 1000000, "earlier-1m": 1000000, "earlier-272k": 272000, "big-1m": 1000000,
		"small-131k": 124518, "small-131k-fast": 124518, "wide-2m": 2000000, "wide-2m-reasoning": 2000000,
	}
	return list, windows
}

func TestNextAssistantModelSkipsAWindowTooSmallForTheConversation(t *testing.T) {
	list, windows := recordedFallbackList()
	fit := ModelFit{need: windowNeed(193884), prefer: 1000000, windows: windows}
	if got, ok := NextModel(list, "big-1m", map[string]bool{"big-1m": true}, fit); !ok || got != "wide-2m" {
		t.Fatalf("selected %q %v, want wide-2m: the 131k entries cannot hold a 194k-token conversation", got, ok)
	}
	// Without the windows the order is the list's, as before: the next entry.
	if got, ok := NextModel(list, "big-1m", map[string]bool{"big-1m": true}, ModelFit{}); !ok || got != "small-131k" {
		t.Fatalf("with no windows known selected %q %v, want the next entry small-131k", got, ok)
	}
}

// The models before the failed one are tried too, after those following it (#10277).
func TestNextAssistantModelWrapsToTheModelsBeforeTheFailedOne(t *testing.T) {
	list, windows := recordedFallbackList()
	fit := ModelFit{need: windowNeed(193884), prefer: 1000000, windows: windows}
	used := map[string]bool{"big-1m": true, "wide-2m": true, "wide-2m-reasoning": true}
	if got, ok := NextModel(list, "big-1m", used, fit); !ok || got != "earlier-1m" {
		t.Fatalf("selected %q %v, want earlier-1m from before the failed model", got, ok)
	}
	used["earlier-1m"] = true
	// No 1M model left: one that still holds the conversation, though smaller than the configured model's window.
	if got, ok := NextModel(list, "big-1m", used, fit); !ok || got != "earlier-272k" {
		t.Fatalf("selected %q %v, want earlier-272k", got, ok)
	}
	used["earlier-272k"] = true
	if got, ok := NextModel(list, "big-1m", used, fit); ok {
		t.Fatalf("selected %q, whose window cannot hold the conversation", got)
	}
}

// A model with at least the configured model's window comes before a smaller one that only holds the conversation.
func TestNextAssistantModelPrefersTheConfiguredWindow(t *testing.T) {
	list := proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{
		{ID: "configured"}, {ID: "mid-400k"}, {ID: "unknown"}, {ID: "same-1m"},
	}}
	fit := ModelFit{need: windowNeed(100000), prefer: 1000000,
		windows: map[string]int{"configured": 1000000, "mid-400k": 400000, "same-1m": 1000000}}
	if got, ok := NextModel(list, "configured", map[string]bool{"configured": true}, fit); !ok || got != "same-1m" {
		t.Fatalf("selected %q %v, want same-1m", got, ok)
	}
	// None as large: the list's order among those that hold it, a model whose window is not known included.
	fit.prefer = 2000000
	if got, ok := NextModel(list, "configured", map[string]bool{"configured": true}, fit); !ok || got != "mid-400k" {
		t.Fatalf("selected %q %v, want mid-400k", got, ok)
	}
	// Nothing known of the conversation: no window is too small.
	fit.need, fit.prefer = 0, 0
	fit.windows["mid-400k"] = 1000
	if got, ok := NextModel(list, "configured", map[string]bool{"configured": true}, fit); !ok || got != "mid-400k" {
		t.Fatalf("selected %q %v, want mid-400k", got, ok)
	}
}

func TestNextAssistantModelFollowsLauncherOrderOnce(t *testing.T) {
	list := proto.LauncherModels{Models: []proto.AgentModel{
		{ID: "default", Default: true},
		{ID: "primary", Resolved: "resolved-primary"},
		{ID: "fallback", Resolved: "resolved-fallback"},
		{ID: "third"},
	}}
	if got, ok := NextModel(list, "resolved-primary", map[string]bool{"resolved-primary": true, "primary": true}, ModelFit{}); !ok || got != "fallback" {
		t.Fatalf("next after a resolved alias = %q %v", got, ok)
	}
	if got, ok := NextModel(list, "fallback", map[string]bool{"fallback": true}, ModelFit{}); !ok || got != "third" {
		t.Fatalf("next after fallback = %q %v", got, ok)
	}
	if got, ok := NextModel(list, "custom", map[string]bool{"custom": true}, ModelFit{}); !ok || got != "primary" {
		t.Fatalf("a custom current model starts with the first concrete entry = %q %v", got, ok)
	}
	// Past the last entry the list goes on from the top (#10277); it is exhausted once every entry was tried.
	if got, ok := NextModel(list, "third", map[string]bool{"third": true}, ModelFit{}); !ok || got != "primary" {
		t.Fatalf("next after the last entry = %q %v, want primary", got, ok)
	}
	tried := map[string]bool{"third": true, "primary": true, "fallback": true}
	if got, ok := NextModel(list, "third", tried, ModelFit{}); ok || got != "" {
		t.Fatalf("the exhausted list selected %q", got)
	}
	list.Locked = "the launcher fixes its model"
	if got, ok := NextModel(list, "primary", nil, ModelFit{}); ok || got != "" {
		t.Fatalf("a locked launcher selected %q", got)
	}
}

func TestNextAssistantModelResolvesAnUnreportedDefault(t *testing.T) {
	list := proto.LauncherModels{Models: []proto.AgentModel{
		{ID: "default", Default: true, Resolved: "primary-model"},
		{ID: "primary-model"},
		{ID: "fallback-model"},
	}}
	if got, ok := NextModel(list, "", map[string]bool{}, ModelFit{}); !ok || got != "fallback-model" {
		t.Fatalf("an unreported default selected %q %v, want the genuinely different fallback-model", got, ok)
	}
	codex := proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model", Default: true}, {ID: "fallback-model"}}}
	if got, ok := NextModel(codex, "", nil, ModelFit{}); !ok || got != "fallback-model" {
		t.Fatalf("a native default model selected %q %v, want fallback-model", got, ok)
	}
	if got, ok := NextModel(list, "default", nil, ModelFit{}); !ok || got != "fallback-model" {
		t.Fatalf("the literal default alias selected %q %v, want fallback-model", got, ok)
	}
}
