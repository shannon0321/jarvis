package node

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestCompactRecoveryDeliveryRetryAndRestart(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/example"})
	n.contextCompacted(id)
	st, _ := n.state.Get(id)
	if st.RecoveryPending == "" {
		t.Fatal("compaction did not create a checkpoint")
	}
	// Serialize the durable node record: a restart must retain an undelivered checkpoint.
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var loaded sessions.Record
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	n.state = newState()
	n.state.Put(id, loaded)
	answer := contextAnswer{RecoveryID: loaded.RecoveryPending, Recovery: `<persona-context checkpoint="test">recovery</persona-context>`}
	first, _ := n.turnContext(id, answer) // failed delivery: no commit
	second, commit := n.turnContext(id, answer)
	if first != second || !strings.Contains(second, "recovery") {
		t.Fatal("failed delivery consumed recovery")
	}
	commit()
	st, _ = n.state.Get(id)
	if st.RecoveryPending != "" {
		t.Fatal("confirmed delivery did not consume recovery")
	}
	if duplicate, _ := n.turnContext(id, answer); strings.Contains(duplicate, "recovery") {
		t.Fatal("consumed checkpoint was delivered twice")
	}
	n.contextCompacted(id)
	fresh, _ := n.state.Get(id)
	if fresh.RecoveryPending == answer.RecoveryID {
		t.Fatal("new compaction reused its checkpoint")
	}
	_, staleCommit := n.turnContext(id, answer)
	staleCommit()
	freshAfter, _ := n.state.Get(id)
	if freshAfter.RecoveryPending != fresh.RecoveryPending {
		t.Fatal("stale delivery consumed a newer checkpoint")
	}
}

func TestCompactRecoverySummaryInstructionsReachRuntimes(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	instructions := prompts.RenderCompactInstructions("zh-Hans")
	n.state.Put(id, sessions.Record{CompactInstructions: instructions})
	if got := n.assistantCompactCommand(id); got != "/compact "+instructions {
		t.Fatalf("Claude command: %q", got)
	}
	args := codexCompactPromptArgs(instructions)
	var decoded string
	if len(args) != 2 || args[0] != "-c" {
		t.Fatalf("args=%q", args)
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(args[1], "compact_prompt=")), &decoded); err != nil || decoded != instructions {
		t.Fatalf("Codex compact prompt: %v %q", err, decoded)
	}
}

func TestCompactRecoveryDoesNotFetchIntentionallyOmittedContext(t *testing.T) {
	n, asked := compactRecoveryTestNode(t, func(string, json.RawMessage) (any, error) { return contextAnswer{Text: "PRIVATE_OWNER_STATE"}, nil })
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/example"})
	n.contextCompacted(id)
	block, commit := n.turnContext(id, contextAnswer{}) // guest/public delivery intentionally supplied no context
	commit()
	if block != "" || asked.Load() != 0 {
		t.Fatalf("omitted context fetched owner state: %q (%d asks)", block, asked.Load())
	}
	st, _ := n.state.Get(id)
	if st.RecoveryPending == "" {
		t.Fatal("omitted context consumed a future authorized recovery")
	}
}

func TestCompactRecoveryRefreshesOnlyAPrefetchFromBeforeItsCheckpoint(t *testing.T) {
	n, asked := compactRecoveryTestNode(t, func(method string, raw json.RawMessage) (any, error) {
		var p struct {
			RecoveryID string `json:"recovery_id"`
		}
		if method != "assistant.context" {
			return nil, &rpc.Error{Code: "unexpected", Message: method}
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		out := contextAnswer{Text: "snapshot", RecoveryID: p.RecoveryID}
		if p.RecoveryID != "" {
			out.Recovery = "recovered checkpoint"
		}
		return out, nil
	})
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/example"})
	prefetched := n.assistantContext(id)
	n.contextCompacted(id)
	block, commit := n.turnContext(id, prefetched)
	if !strings.Contains(block, "recovered checkpoint") || asked.Load() != 2 {
		t.Fatalf("prefetch not refreshed: %q (%d asks)", block, asked.Load())
	}
	commit()
	// A request already made for this checkpoint must not be fetched again after an empty/unsupported answer.
	n.contextCompacted(id)
	current := n.assistantContext(id)
	current.Recovery, current.RecoveryID = "", ""
	_, _ = n.turnContext(id, current)
	if asked.Load() != 3 {
		t.Fatalf("same-checkpoint answer retried immediately: %d asks", asked.Load())
	}
}

// The context call says which message it is for when the send does, and the refresh of a prefetch keeps it; a call that
// is for no send says nothing (an older hub ignores the field either way).
func TestContextCallSaysWhetherItIsForASupervisionMessage(t *testing.T) {
	var got []string
	n, _ := compactRecoveryTestNode(t, func(method string, raw json.RawMessage) (any, error) {
		var p struct {
			Supervision *bool `json:"supervision"`
		}
		_ = json.Unmarshal(raw, &p)
		switch {
		case p.Supervision == nil:
			got = append(got, "none")
		case *p.Supervision:
			got = append(got, "supervision")
		default:
			got = append(got, "other")
		}
		return contextAnswer{Text: "snapshot"}, nil
	})
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/example"})
	n.assistantContext(id, true)
	n.assistantContext(id, false)
	n.assistantContext(id)
	prefetched := n.assistantContext(id, true)
	n.contextCompacted(id)
	n.turnContext(id, prefetched) // refreshed for the same message
	if want := []string{"supervision", "other", "none", "supervision", "supervision"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the calls said %v, want %v", got, want)
	}
}

// A conversation the manager gives no records after a compaction (a side one) is answered with the checkpoint and no
// text: it is settled then, or every message after it would count as the first since a compaction.
func TestACompactRecoveryWithNothingToSayIsSettled(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	pending := func(n *Node) string { st, _ := n.state.Get(id); return st.RecoveryPending }
	settle := map[string]func(*testing.T, *Node){
		"with the next message": func(_ *testing.T, n *Node) {
			_, commit := n.turnContext(id, n.assistantContext(id))
			commit()
		},
		"by the native hook": func(t *testing.T, n *Node) {
			n.procs[id] = &assistantProc{id: id, agent: "claude"}
			if out := n.compactRecoveryStart(t.Context(), sockRequest{Kind: "hook"}, compactStartHook(id)); out != nil {
				t.Errorf("a hook output without a text: %+v", out)
			}
		},
	}
	for name, by := range settle {
		t.Run(name, func(t *testing.T) {
			owed := false
			n, _ := compactRecoveryTestNode(t, func(_ string, raw json.RawMessage) (any, error) {
				var p contextAnswer
				if err := json.Unmarshal(raw, &p); err != nil || owed {
					return contextAnswer{}, err // the manager could not read the records yet
				}
				return contextAnswer{RecoveryID: p.RecoveryID}, nil
			})
			n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/example"})
			n.contextCompacted(id)
			owed = true
			if by(t, n); pending(n) == "" {
				t.Fatal("a recovery still owed was dropped")
			}
			owed = false
			if by(t, n); pending(n) != "" {
				t.Fatal("a recovery with nothing to say is owed for ever")
			}
		})
	}
}
