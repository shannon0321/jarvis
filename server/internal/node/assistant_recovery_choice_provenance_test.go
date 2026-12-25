package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const recoveryChoiceProvenanceID = "11111111-2222-3333-4444-555555555555"

func recoveryChoiceExecution(model, effort, fingerprint string) modelExecution {
	return modelExecution{Model: model, Effort: effort, UseEffort: true, Fingerprint: fingerprint, IsMain: true}
}

func recoveryChoiceRecord(returning bool) *proto.ModelRecovery {
	return &proto.ModelRecovery{
		From: "primary-model", To: "fallback-model", Reason: proto.ModelRecoveryReasonServer,
		At: time.Now().UTC(), Returning: returning,
		Choice: &proto.ModelRecoveryChoice{Launcher: "claude", Effort: "high", UseEffort: true, Fingerprint: "fp-high"},
	}
}

func recoveryChoiceHold(n *Node, from, to modelExecution, at, until time.Time) {
	n.fallbacks = map[string]*assistantFallback{recoveryChoiceProvenanceID: {
		launcher: "claude", from: from, to: to, at: at, until: until,
	}}
}

// recoveryChoiceClassify is the ordinary-send classification seam, before process selection or delivery.
func recoveryChoiceClassify(n *Node, launcher string, asked modelExecution) modelExecution {
	return n.heldFallback(recoveryChoiceProvenanceID, launcher, asked)
}

func recoveryChoiceFailure(p *assistantProc) string {
	p.replyModel = p.model.Model
	if p.replyModel == "" {
		p.replyModel = "primary-model"
	}
	p.repliedAt = time.Now()
	return "There is an issue with the selected model (primary-model). It may not exist or you may not have access to it."
}

func recoveryChoiceFail(t *testing.T, n *Node, sent chan modelExecution, p *assistantProc) modelExecution {
	t.Helper()
	if !n.recoverAssistantResult(p, true, recoveryChoiceFailure(p), "", assistantRecordKind) {
		t.Fatal("the model failure did not enter recovery")
	}
	return waitRecoverySend(t, sent)
}

// Worker recovery retains its previous per-choice retry budgets and busy-turn provenance.
func workerRecoveryChoiceExecution(model, effort, fingerprint string) modelExecution {
	m := recoveryChoiceExecution(model, effort, fingerprint)
	m.IsMain = false
	return m
}

func TestWorkerRecoveryChoiceProvenanceRetries(t *testing.T) {
	from := workerRecoveryChoiceExecution("primary-model", "high", "fp-high")
	to := workerRecoveryChoiceExecution("fallback-model", "high", "fp-high")
	now := time.Now()

	t.Run("explicit new pick gets its own first retry", func(t *testing.T) {
		n, sent := recoveryTestNode(t, recoveryChoiceProvenanceID, false, false)
		recoveryChoiceHold(n, from, to, now, now.Add(assistantFallbackHold))
		picked := workerRecoveryChoiceExecution("last-model", "low", "fp-new-pick")
		p := &assistantProc{id: recoveryChoiceProvenanceID, agent: "claude", launcher: "claude", model: picked}
		n.procs[recoveryChoiceProvenanceID] = p
		if got := recoveryChoiceFail(t, n, sent, p); !sameModelChoice(got, picked) {
			t.Fatalf("explicit pick's first failure selected %+v, want one same-choice retry %+v", got, picked)
		}
		n.mu.Lock()
		r := n.recoveries[recoveryChoiceProvenanceID]
		n.mu.Unlock()
		if r == nil || !sameModelChoice(r.from, picked) {
			t.Fatalf("the new turn inherited the old chain's provenance: %+v", r)
		}
	})

	t.Run("explicit pick of old fallback gets its own first retry", func(t *testing.T) {
		n, sent := recoveryTestNode(t, recoveryChoiceProvenanceID, false, false)
		n.putModelRecovery(recoveryChoiceProvenanceID, recoveryChoiceRecord(false))
		recoveryChoiceHold(n, from, to, now, now.Add(assistantFallbackHold))
		picked := workerRecoveryChoiceExecution("fallback-model", "low", "fp-explicit-fallback")
		if got := recoveryChoiceClassify(n, "claude", picked); !sameModelChoice(got, picked) {
			t.Fatalf("old-fallback pick was rewritten before its turn: %+v", got)
		}
		p := &assistantProc{id: recoveryChoiceProvenanceID, agent: "claude", launcher: "claude", model: picked}
		n.procs[recoveryChoiceProvenanceID] = p
		if got := recoveryChoiceFail(t, n, sent, p); !sameModelChoice(got, picked) {
			t.Fatalf("explicit old-fallback pick did not get its own first retry: got %+v, want %+v", got, picked)
		}
	})

	for _, tc := range []struct {
		name       string
		from, to   modelExecution
		legacyJSON bool
	}{
		{
			name: "new record exact held to identity",
			from: from, to: to,
		},
		{
			name:       "legacy unfingerprinted exact held to identity",
			from:       modelExecution{Model: "primary-model", IsMain: false},
			to:         modelExecution{Model: "fallback-model", IsMain: false},
			legacyJSON: true,
		},
	} {
		t.Run(tc.name+" gets its own first retry after delivery", func(t *testing.T) {
			f := cliTest(t)
			script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init","claude_code_version":"2.1.322"}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default","displayName":"Default"},{"value":"primary-model","resolvedModel":"primary-model","displayName":"Primary"},{"value":"fallback-model","resolvedModel":"fallback-model","displayName":"Fallback"},{"value":"last-model","resolvedModel":"last-model","displayName":"Last"}]}}}' ;;
    *'"type":"control_request"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s"}}\n' "$id" ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
      echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"fallback-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
      echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answered on explicit fallback"}},"parent_tool_use_id":null}'
      echo '{"type":"result","subtype":"success","is_error":false,"result":"answered on explicit fallback"}' ;;
  esac
done
`
			if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
				t.Fatal(err)
			}
			models, send := assistantRecoveryModels, assistantRecoverySend
			t.Cleanup(func() { assistantRecoveryModels, assistantRecoverySend = models, send })
			assistantRecoveryModels = func(*Node, *assistantProc, string) proto.LauncherModels {
				return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}, {ID: "last-model"}}}
			}
			sent := make(chan modelExecution, 1)
			assistantRecoverySend = func(_ context.Context, _ *Node, _ *assistantProc, _, _ string, execution modelExecution) error {
				sent <- execution
				return nil
			}

			cwd := t.TempDir()
			f.n.state.Put(recoveryChoiceProvenanceID, sessions.Record{
				Launcher: "claude", Cwd: cwd, Model: tc.from.Model, ModelEffort: tc.from.Effort,
				ModelFingerprint: tc.from.Fingerprint, IsMain: false,
			})
			marker := recoveryChoiceRecord(false)
			if tc.legacyJSON {
				marker = &proto.ModelRecovery{From: "primary-model", To: "fallback-model", Reason: proto.ModelRecoveryReasonServer, At: now.UTC()}
			}
			f.n.putModelRecovery(recoveryChoiceProvenanceID, marker)
			recoveryChoiceHold(f.n, tc.from, tc.to, now, now.Add(assistantFallbackHold))

			// This is an ordinary explicit send, not a recovery resend: its execution is byte-for-byte the held to choice.
			id, err := f.n.assistantSend(context.Background(), recoveryChoiceProvenanceID, cwd, "claude", "explicit fallback pick", nil, "", "", tc.to)
			if err != nil {
				t.Fatal(err)
			}
			if id != recoveryChoiceProvenanceID {
				t.Fatalf("delivered conversation %q, want %q", id, recoveryChoiceProvenanceID)
			}
			f.idle(t, id)
			p := f.proc(id)
			if p == nil || !sameModelChoice(p.model, tc.to) {
				t.Fatalf("the delivered process did not retain the exact explicit execution: %+v", p)
			}
			if got := recoveryChoiceFail(t, f.n, sent, p); !sameModelChoice(got, tc.to) {
				t.Fatalf("delivered exact old-fallback pick did not get its own first retry: got %+v, want %+v", got, tc.to)
			}
			f.n.mu.Lock()
			turn := f.n.recoveries[id]
			f.n.mu.Unlock()
			if turn == nil || !sameModelChoice(turn.from, tc.to) {
				t.Fatalf("delivered exact old-fallback pick kept conversation-wide instead of per-turn provenance: %+v", turn)
			}
			if f.n.modelRecovery(id) != nil {
				t.Fatal("the delivered explicit pick left the old recovery chain active")
			}
		})
	}

	t.Run("unchanged old request keeps bounded sticky fallback", func(t *testing.T) {
		n, sent := recoveryTestNode(t, recoveryChoiceProvenanceID, false, false)
		recoveryChoiceHold(n, from, to, now, now.Add(-time.Minute))
		p := &assistantProc{id: recoveryChoiceProvenanceID, agent: "claude", launcher: "claude", model: from}
		n.procs[recoveryChoiceProvenanceID] = p
		if got := recoveryChoiceFail(t, n, sent, p); got.Model != "fallback-model" {
			t.Fatalf("unchanged request inside sticky window used %q, want direct bounded fallback", got.Model)
		}
	})

	t.Run("aged exact request earns a fresh same-model retry", func(t *testing.T) {
		n, sent := recoveryTestNode(t, recoveryChoiceProvenanceID, false, false)
		recoveryChoiceHold(n, from, to, now.Add(-assistantRefusalSticky-time.Minute), now.Add(-assistantRefusalSticky))
		p := &assistantProc{id: recoveryChoiceProvenanceID, agent: "claude", launcher: "claude", model: from}
		n.procs[recoveryChoiceProvenanceID] = p
		if got := recoveryChoiceFail(t, n, sent, p); !sameModelChoice(got, from) {
			t.Fatalf("aged request used %+v, want a fresh same-choice retry", got)
		}
	})

	t.Run("older busy held to real newer delivery exhausts original used chain", func(t *testing.T) {
		f := cliTest(t)
		script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init","claude_code_version":"2.1.322"}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"primary-model","resolvedModel":"primary-model","displayName":"Primary"},{"value":"fallback-model","resolvedModel":"fallback-model","displayName":"Fallback"}]}}}' ;;
    *'"type":"control_request"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s"}}\n' "$id" ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl" ;;
  esac
done
`
		if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
		models, send := assistantRecoveryModels, assistantRecoverySend
		t.Cleanup(func() { assistantRecoveryModels, assistantRecoverySend = models, send })
		// Both models were used by the older chain. Its next step must exhaust, never wrap to primary or retry fallback.
		assistantRecoveryModels = func(*Node, *assistantProc, string) proto.LauncherModels {
			return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}}}
		}
		sent := make(chan modelExecution, 2)
		assistantRecoverySend = func(_ context.Context, _ *Node, _ *assistantProc, _, _ string, execution modelExecution) error {
			sent <- execution
			return nil
		}

		cwd := t.TempDir()
		f.n.state.Put(recoveryChoiceProvenanceID, sessions.Record{
			Launcher: "claude", Cwd: cwd, Model: from.Model, ModelEffort: from.Effort,
			ModelFingerprint: from.Fingerprint, IsMain: false,
		})
		f.n.putModelRecovery(recoveryChoiceProvenanceID, recoveryChoiceRecord(false))
		recoveryChoiceHold(f.n, from, to, now, now.Add(assistantFallbackHold))
		old := &assistantTurnRecovery{
			budget:   recoveryBudgetForTest(map[string]bool{"primary-model": true, "fallback-model": true}, map[string]bool{"primary-model": true, "fallback-model": true}, "primary-model", "fallback-model"),
			launcher: "claude", from: from, switched: true,
			lastResult: "API Error: 503 no eligible upstream account is currently available",
		}
		id, err := f.n.assistantSend(t.Context(), recoveryChoiceProvenanceID, cwd, "claude", "older held fallback turn", nil, "", "", to)
		if err != nil {
			t.Fatal(err)
		}
		p := f.proc(id)
		if p == nil || !sameModelChoice(p.model, to) {
			t.Fatalf("the older held fallback turn was not delivered: %+v", p)
		}
		old.proc = p
		f.n.mu.Lock()
		f.n.recoveries = map[string]*assistantTurnRecovery{id: old}
		f.n.mu.Unlock()
		p.mu.Lock()
		p.turnRecovery = old
		p.mu.Unlock()

		newer := workerRecoveryChoiceExecution("primary-model", "low", "fp-low")
		if _, err := f.n.assistantSend(context.Background(), id, cwd, "claude", "newer explicit primary low", nil, "", "", newer); err != nil {
			t.Fatal(err)
		}
		cliWait(t, "both inputs on the retained busy process", func() bool {
			return strings.Count(f.file("user.jsonl"), `"type":"user"`) == 2
		})
		if got := f.proc(id); got != p || !sameModelChoice(got.model, to) {
			t.Fatalf("the newer send replaced the older busy process or rewrote its execution: %+v", got)
		}

		if !f.n.recoverAssistantResult(p, true, recoveryChoiceFailure(p), "", assistantRecordKind) {
			t.Fatal("the older fallback failure did not enter recovery")
		}
		var unexpected *modelExecution
		waitRecovery(t, "the original used primary+fallback chain to exhaust", func() bool {
			select {
			case got := <-sent:
				unexpected = &got
				return true
			default:
			}
			f.n.mu.Lock()
			active := f.n.recoveries[id]
			f.n.mu.Unlock()
			return active == nil
		})
		if unexpected != nil {
			t.Fatalf("older used-up chain sent another attempt on %q instead of exhausting: %+v", unexpected.Model, *unexpected)
		}
		if marker := f.n.modelRecovery(id); marker != nil && marker.ChainExhausted {
			t.Fatal("worker recovery published a protected-conversation marker")
		}
		select {
		case got := <-sent:
			t.Fatalf("exhaustion was followed by an unexpected send on %q", got.Model)
		default:
		}
	})

	// A newer primary/low pick is delivered while the original primary/high turn is still busy. Cancelling the
	// conversation-wide chain must not rewrite the older turn's own budget or the model its failure advances to.
	for _, tc := range []struct {
		name         string
		execution    modelExecution
		budget       assistantrt.RecoveryBudget
		switched     bool
		want         string
		wantSameTurn bool
	}{
		{
			name: "older busy from first failure", execution: from,
			budget: recoveryBudgetForTest(map[string]bool{}, map[string]bool{"primary-model": true}, "primary-model"),
			want:   "primary-model", wantSameTurn: true,
		},
		{
			name: "older busy from after its retry", execution: from,
			budget: recoveryBudgetForTest(map[string]bool{"primary-model": true}, map[string]bool{"primary-model": true}, "primary-model"),
			want:   "fallback-model",
		},
		{
			name: "older busy held to after its retry", execution: to,
			budget: recoveryBudgetForTest(map[string]bool{"primary-model": true, "fallback-model": true}, map[string]bool{"primary-model": true, "fallback-model": true}, "primary-model"), switched: true,
			want: "last-model",
		},
	} {
		t.Run(tc.name+" survives newer pick", func(t *testing.T) {
			n, sent := recoveryTestNode(t, recoveryChoiceProvenanceID, false, false)
			marker := recoveryChoiceRecord(true)
			n.putModelRecovery(recoveryChoiceProvenanceID, marker)
			recoveryChoiceHold(n, from, to, now, now.Add(assistantFallbackHold))
			p := &assistantProc{id: recoveryChoiceProvenanceID, agent: "claude", launcher: "claude", model: tc.execution, busy: true}
			old := &assistantTurnRecovery{
				budget: tc.budget, launcher: "claude", from: from, switched: tc.switched,
				proc: p,
			}
			n.procs[recoveryChoiceProvenanceID] = p
			n.recoveries = map[string]*assistantTurnRecovery{recoveryChoiceProvenanceID: old}

			n.cancelAssistantRecovery(recoveryChoiceProvenanceID) // the ordinary newer send's takeover
			newer := workerRecoveryChoiceExecution("primary-model", "low", "fp-newer")
			newer = recoveryChoiceClassify(n, "claude", newer)
			st, _ := n.state.Get(recoveryChoiceProvenanceID)
			st.Model, st.ModelEffort, st.ModelFingerprint = newer.Model, newer.Effort, newer.Fingerprint
			n.state.Put(recoveryChoiceProvenanceID, st)

			got := recoveryChoiceFail(t, n, sent, p)
			if got.Model != tc.want || tc.wantSameTurn && !sameModelChoice(got, tc.execution) {
				t.Fatalf("older turn after newer pick selected %+v, want model %q with its original retry budget", got, tc.want)
			}
		})
	}
}
