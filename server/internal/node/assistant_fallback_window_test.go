package node

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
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

func TestAssistantFallbackFitReadsTheConversationAndTheCatalog(t *testing.T) {
	list, windows := recordedFallbackList()
	wins, ctxOf := assistantRecoveryWindows, assistantRecoveryContext
	t.Cleanup(func() { assistantRecoveryWindows, assistantRecoveryContext = wins, ctxOf })
	assistantRecoveryWindows = func(*Node, string, string, proto.LauncherModels) map[string]int { return windows }
	assistantRecoveryContext = func(*Node, string) (int, int) { return 193884, 1000000 }
	n := assistantNode(t)
	windows["intermediate"] = 400000
	list.Models = append([]proto.AgentModel{{ID: "intermediate"}}, list.Models...)
	for _, c := range []struct {
		configured, current, want string
	}{
		{"earlier-272k", "wide-2m-reasoning", "intermediate"},
		{"", "wide-2m-reasoning", "earlier-1m"},
		{"custom-id", "intermediate", "earlier-1m"},
		{"custom-id", "custom-too", "earlier-1m"},
	} {
		fit := n.assistantFallbackFit("id", "codex", list, c.configured, c.current)
		if need, known := fit.Requirement(); need != 242355 || !known {
			t.Errorf("%s/%s: needed %d tokens, known windows = %v", c.configured, c.current, need, known)
		}
		if got, ok := assistantrt.NextModel(list, c.current, nil, fit); !ok || got != c.want {
			t.Errorf("%s/%s: selected %q (%v), want %q", c.configured, c.current, got, ok, c.want)
		}
	}
}

// The recorded failure end to end: the chain goes to a model that holds the conversation.
func TestAssistantRecoveryChoosesAFallbackThatHoldsTheConversation(t *testing.T) {
	list, windows := recordedFallbackList()
	models, send, wins, ctxOf := assistantRecoveryModels, assistantRecoverySend, assistantRecoveryWindows, assistantRecoveryContext
	t.Cleanup(func() {
		assistantRecoveryModels, assistantRecoverySend, assistantRecoveryWindows, assistantRecoveryContext = models, send, wins, ctxOf
	})
	assistantRecoveryModels = func(*Node, *assistantProc, string) proto.LauncherModels { return list }
	assistantRecoveryWindows = func(*Node, string, string, proto.LauncherModels) map[string]int { return windows }
	assistantRecoveryContext = func(*Node, string) (int, int) { return 193884, 1000000 }
	selected := ""
	assistantRecoverySend = func(_ context.Context, _ *Node, _ *assistantProc, _, _ string, execution modelExecution) error {
		selected = execution.Model
		return nil
	}
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	p := &assistantProc{id: id, agent: "codex"}
	n.procs[id] = p
	r := &assistantTurnRecovery{budget: recoveryBudgetForTest(map[string]bool{"big-1m": true}, map[string]bool{"big-1m": true}), schedule: activeRecoveryForTest(),
		from: modelExecution{Model: "big-1m"}}
	n.recoveries = map[string]*assistantTurnRecovery{id: r}
	n.runAssistantRecovery(p, r, "codex", "", modelExecution{Model: "big-1m"}, "big-1m", false)
	if selected != "wide-2m" {
		t.Fatalf("selected %q, want wide-2m", selected)
	}
}

func TestAssistantRecoveryReadsNativeModelCache(t *testing.T) {
	n := assistantNode(t)
	n.home = t.TempDir()
	home := n.codexHome()
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	cache := `{"models":[{"slug":"small","context_window":131072,"effective_context_window_percent":95},
		{"slug":"big","context_window":1000000,"effective_context_window_percent":100},
		{"slug":"plain","context_window":272000},{"slug":"none","context_window":null}]}`
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(cache), 0600); err != nil {
		t.Fatal(err)
	}
	p := &assistantProc{agent: "codex"}
	list := assistantRecoveryModels(n, p, "codex")
	if len(list.Models) != 4 {
		t.Fatalf("catalog %v, want four local models", list.Models)
	}
	windows := assistantRecoveryWindows(n, p.id, "codex", list)
	want := map[string]int{"small": 124518, "big": 1000000, "plain": 272000}
	if !maps.Equal(windows, want) {
		t.Fatalf("windows %v, want %v", windows, want)
	}
	if list := assistantRecoveryModels(n, p, "private-custom"); len(list.Models) != 0 {
		t.Fatalf("unrelated launcher inherited default Codex catalog: %v", list.Models)
	}
}
