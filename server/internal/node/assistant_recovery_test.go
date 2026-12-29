package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Account pool exhaustion finishes the turn without another model request.
func TestAssistantAccountPoolExhaustionDoesNotRetry(t *testing.T) {
	f := cliTest(t)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init"}'
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
    count=$(cat "$CLI_FAKE_DIR/refusals" 2>/dev/null || echo 0)
    if [ "$count" -eq 0 ]; then
      echo 1 > "$CLI_FAKE_DIR/refusals"
      echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"API Error: 503 no eligible upstream account is currently available"}'
    else
      echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
      echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answered"}},"parent_tool_use_id":null}'
      echo '{"type":"result","subtype":"success","is_error":false,"result":"answered"}'
    fi ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if got := f.file("user.jsonl"); strings.Count(got, `"type":"user"`) != 1 || strings.Count(got, "original request") != 1 {
		t.Fatalf("node started a retry instead of waiting for the manager: %s", got)
	}
}

func TestAssistantDirectOwnerMainTurnContinuesAfter5xxOnce(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, tc := range []struct {
		name        string
		owner       bool
		reconnected bool
		want        bool
	}{
		{name: "direct owner", owner: true, want: true},
		{name: "unattested input"},
		{name: "connection ended", owner: true, reconnected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := assistantNode(t)
			n.recoveryClosed = tc.reconnected
			n.state.Put(id, sessions.Record{Launcher: "claude", IsMain: true})
			var input strings.Builder
			p := &assistantProc{id: id, agent: "claude", launcher: "claude", busy: true, ownerTurn: tc.owner,
				exited: make(chan struct{}), stdin: nopCloser{&input}, model: modelExecution{IsMain: true}}
			n.procs[id] = p
			const failure = "API Error: 503 Service Unavailable"
			if got := n.recoverAssistantResult(p, true, failure); got != tc.want {
				t.Fatalf("recovery started = %v, want %v", got, tc.want)
			}
			if !tc.want {
				if input.Len() != 0 {
					t.Fatal("ineligible turn wrote a continuation")
				}
				return
			}
			waitHandoverRecovery(t, n)
			if writes := strings.Count(input.String(), `"type":"user"`); writes != 1 || !strings.Contains(input.String(), "Persona:") {
				t.Fatalf("expected one continuation, got %q", input.String())
			}
			if n.recoverAssistantResult(p, true, failure) || n.procs[id] != p {
				t.Fatal("a second failure restarted or retried the conversation")
			}
		})
	}
}

// The user's model is not automatically a bad configuration: a gateway can call a model that answered moments ago
// missing. The real process/stream-json seam retries it once, without repeating the owner's message (#5234).
func TestAssistantTransientErrorRetriesAModelThatJustAnswered(t *testing.T) {
	f := cliTest(t)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init"}'
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
    count=$(cat "$CLI_FAKE_DIR/failures" 2>/dev/null || echo 0)
    if [ "$count" -eq 0 ]; then
      echo 1 > "$CLI_FAKE_DIR/failures"
      echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
      echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"first answer"}},"parent_tool_use_id":null}'
      printf '{"type":"assistant","uuid":"first","timestamp":"2026-11-10T00:00:00Z","message":{"role":"assistant","model":"primary-model","content":[{"type":"text","text":"first answer"}]}}\n' >> "$CLI_FAKE_DIR/transcript.jsonl"
      echo '{"type":"result","subtype":"success","is_error":false,"result":"first answer"}'
    elif [ "$count" -eq 1 ]; then
      echo 2 > "$CLI_FAKE_DIR/failures"
      echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"There is an issue with the selected model (primary-model). It may not exist or you may not have access to it."}'
    else
      echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
      echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"recovered answer"}},"parent_tool_use_id":null}'
      printf '{"type":"assistant","uuid":"recovered","timestamp":"2026-11-10T00:01:00Z","message":{"role":"assistant","model":"primary-model","content":[{"type":"text","text":"recovered answer"}]}}\n' >> "$CLI_FAKE_DIR/transcript.jsonl"
      echo '{"type":"result","subtype":"success","is_error":false,"result":"recovered answer"}'
    fi ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	f.n.setPath(id, filepath.Join(f.dir, "transcript.jsonl"))
	if _, err := f.n.assistantSend(context.Background(), id, t.TempDir(), "claude", "next request", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	got := f.file("user.jsonl")
	if strings.Count(got, "next request") != 1 {
		t.Fatalf("the owner's message was not sent exactly once: %s", got)
	}
	var retryText string
	for _, raw := range strings.Split(strings.TrimSpace(got), "\n") {
		var line struct {
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatal(err)
		}
		for _, block := range line.Message.Content {
			if block.Text == prompts.RenderModelRetry() {
				retryText = block.Text
			}
		}
	}
	if retryText != prompts.RenderModelRetry() {
		t.Fatalf("a transient model route did not use the retry prompt: %s", got)
	}
	if p := f.proc(id); p == nil || p.replyModel != "primary-model" || p.repliedAt.IsZero() {
		t.Fatalf("the recovered model did not answer: %+v", p)
	}
}

func TestAssistantServiceFailureDoesNotSwitchLauncher(t *testing.T) {
	f := cliTest(t)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init"}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
model=primary-model
case "$*" in *'--model fallback-model'*) model=fallback-model ;; esac
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default","displayName":"Default"},{"value":"primary-model","resolvedModel":"primary-model","displayName":"Primary"},{"value":"fallback-model","resolvedModel":"fallback-model","displayName":"Fallback"}]}}}' ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
      count=$(cat "$CLI_FAKE_DIR/attempts" 2>/dev/null || echo 0)
      count=$((count+1))
      echo "$count" > "$CLI_FAKE_DIR/attempts"
      if [ "$count" -le 2 ]; then
        if [ "$count" -eq 2 ]; then
          echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
        fi
        echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"API Error: 503 no eligible upstream account is currently available"}'
      else
        printf '{"type":"stream_event","event":{"type":"message_start","message":{"model":"%s","usage":{"input_tokens":5}}},"parent_tool_use_id":null}\n' "$model"
        printf '{"type":"assistant","uuid":"final","timestamp":"2026-11-10T00:00:00Z","message":{"role":"assistant","model":"%s","content":[{"type":"text","text":"answered by fallback"}]}}\n' "$model" >> "$CLI_FAKE_DIR/transcript.jsonl"
        echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answered by fallback"}},"parent_tool_use_id":null}'
        echo '{"type":"result","subtype":"success","is_error":false,"result":"answered by fallback"}'
      fi ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.n.mu.Lock()
	f.n.paths[id] = filepath.Join(f.dir, "transcript.jsonl")
	f.n.mu.Unlock()
	f.idle(t, id)
	if got := f.file("user.jsonl"); strings.Count(got, `"type":"user"`) != 1 {
		t.Fatalf("node replayed an outage instead of awaiting scheduled recovery: %s", got)
	}
	if got := f.file("cli-argv"); strings.Contains(got, "--model fallback-model") {
		t.Fatalf("temporary outage switched models before manager recovery: %s", got)
	}
}

// A recovery resend is the node continuing the failed turn, not a message the user sent while it answered. The recovery
// holds the failed turn busy, but neither its same-model retry to the running process nor the resend to the next
// model's new process carries the mid-turn note, and neither moves foreground work to the background, even when the
// conversation's messages carry interject_background (the setting on) and its Claude Code takes background_tasks
// (#10178). The fake CLI is the real node process/stream-json seam, not a model call.
func TestAssistantRecoveryResendIsNoInterjection(t *testing.T) {
	f := cliTestBash(t)
	stubHandoverRecovery(t, f.n)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init","claude_code_version":"2.1.322"}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
model=primary-model
case "$*" in *'--model fallback-model'*) model=fallback-model ;; esac
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$CLI_FAKE_DIR/stdin.jsonl"
  case "$line" in
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default","displayName":"Default"},{"value":"primary-model","resolvedModel":"primary-model","displayName":"Primary"},{"value":"fallback-model","resolvedModel":"fallback-model","displayName":"Fallback"}]}}}' ;;
    *'"type":"control_request"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s"}}\n' "$id" ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
      count=$(cat "$CLI_FAKE_DIR/attempts" 2>/dev/null || echo 0)
      count=$((count+1))
      echo "$count" > "$CLI_FAKE_DIR/attempts"
      if [ "$count" -eq 1 ]; then
        echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
        echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"There is an issue with the selected model (primary-model). It may not exist or you may not have access to it."}'
      elif [ "$count" -eq 2 ]; then
        # The same-model retry fails a moment later: any control the node writes after it is in reaches this process.
        echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
        (sleep 0.5; echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"There is an issue with the selected model (primary-model). It may not exist or you may not have access to it."}') &
      else
        printf '{"type":"stream_event","event":{"type":"message_start","message":{"model":"%s","usage":{"input_tokens":5}}},"parent_tool_use_id":null}\n' "$model"
        echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answered by fallback"}},"parent_tool_use_id":null}'
        echo '{"type":"result","subtype":"success","is_error":false,"result":"answered by fallback"}'
      fi ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	// The manager sends every message of a conversation with interject_background while the setting is on.
	f.prepareRecoveryLauncher(t)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "", modelExecution{Fingerprint: "fp", Interject: true})
	if err != nil {
		t.Fatal(err)
	}
	cliWait(t, "the same-model retry, then the next launcher model's resend", func() bool {
		return strings.Count(f.file("user.jsonl"), `"type":"user"`) == 3
	})
	f.idle(t, id)
	if p := f.proc(id); p == nil || p.model.Model != "fallback-model" {
		t.Fatalf("the next model did not answer: %+v", p)
	}
	notes := map[string]bool{
		prompts.RenderInterject(prompts.Interject{}):                 true,
		prompts.RenderInterject(prompts.Interject{Background: true}): true,
	}
	lines := strings.Split(strings.TrimSpace(f.file("user.jsonl")), "\n")
	for i, raw := range lines {
		var line struct {
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatal(err)
		}
		retry, note := false, false
		for _, block := range line.Message.Content {
			retry = retry || block.Text == prompts.RenderModelRetry()
			note = note || notes[block.Text]
		}
		if i > 0 && !retry {
			t.Fatalf("resend %d is not the model retry prompt: %s", i, raw)
		}
		if note {
			t.Errorf("resend %d (%s) carries the mid-turn interjection note: %s", i, map[int]string{0: "the owner's message", 1: "same-model retry", 2: "next model"}[i], raw)
		}
	}
	if got := f.file("stdin.jsonl"); strings.Contains(got, `"subtype":"background_tasks"`) {
		t.Errorf("a recovery resend moved foreground work to the background:\n%s", got)
	}
}

func TestAssistantCodexStructuredRecoveryClasses(t *testing.T) {
	send := assistantRecoverySend
	t.Cleanup(func() { assistantRecoverySend = send })
	for _, tc := range []struct {
		name   string
		info   any
		want   bool
		failed string
	}{
		{"internal server error", "internalServerError", false, "current-turn"},
		{"server overloaded", "serverOverloaded", false, "current-turn"},
		{"rate limit", "rateLimitExceeded", false, "current-turn"},
		{"structured 429", map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": 429}}, false, "current-turn"},
		{"structured 502", map[string]any{"responseTooManyFailedAttempts": map[string]any{"httpStatusCode": 502}}, true, "current-turn"},
		{"superseded structured 502", map[string]any{"responseTooManyFailedAttempts": map[string]any{"httpStatusCode": 502}}, false, "old-turn"},
		{"usage limit", "usageLimitExceeded", false, "current-turn"},
		{"stream lost without a status", map[string]any{"responseStreamDisconnected": map[string]any{"httpStatusCode": nil}}, false, "current-turn"},
		{"request timeout", map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": 408}}, false, "current-turn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			p, c, _ := newFakeCodex(t, n, t.TempDir())
			p.id, c.threadID = testThread, testThread
			p.busy, p.ownerTurn, c.turnID = true, true, "current-turn"
			n.procs[testThread] = p
			called := make(chan struct{}, 1)
			assistantRecoverySend = func(context.Context, *Node, *assistantProc, string, string, modelExecution) error {
				called <- struct{}{}
				return nil
			}
			params, err := json.Marshal(map[string]any{"threadId": testThread, "turn": map[string]any{
				"id": tc.failed, "status": "failed",
				"error": map[string]any{"message": "Internal server error", "codexErrorInfo": tc.info},
			}})
			if err != nil {
				t.Fatal(err)
			}
			c.notification("turn/completed", params)
			waitHandoverRecovery(t, n)
			if got := len(called) == 1; got != tc.want {
				t.Fatalf("recovery called = %t, want %t", got, tc.want)
			}
			p.mu.Lock()
			busy := p.busy
			p.mu.Unlock()
			if wantBusy := tc.want || tc.failed == "old-turn"; busy != wantBusy {
				t.Fatalf("busy = %t, want %t", busy, wantBusy)
			}
		})
	}
}

func TestModelRetryPromptGolden(t *testing.T) {
	goldenNode(t, "model_retry", prompts.RenderModelRetry())
}

func TestAssistantFallbackDoesNotRepeatTheResolvedAlias(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: "opus"}, replyModel: "resolved-opus"}
	p.inventory.Report(nil)
	n.procs[id] = p
	r := &assistantTurnRecovery{budget: recoveryBudgetForTest(map[string]bool{"opus": true}, map[string]bool{"opus": true})}
	n.recoveries = map[string]*assistantTurnRecovery{id: r}

	models := assistantRecoveryModels
	assistantRecoveryModels = func(*Node, *assistantProc, string) proto.LauncherModels {
		return proto.LauncherModels{Models: []proto.AgentModel{
			{ID: "opus", Resolved: "resolved-opus"},
			{ID: "resolved-opus", Resolved: "resolved-opus"},
			{ID: "sonnet", Resolved: "resolved-sonnet"},
		}}
	}
	send := assistantRecoverySend
	selected := make(chan string, 1)
	assistantRecoverySend = func(_ context.Context, _ *Node, _ *assistantProc, _, _ string, execution modelExecution) error {
		selected <- execution.Model
		return nil
	}
	t.Cleanup(func() { assistantRecoveryModels, assistantRecoverySend = models, send })
	if !n.recoverAssistantResult(p, true, "API Error: safeguards flagged") {
		t.Fatal("the failed turn did not enter recovery")
	}
	select {
	case got := <-selected:
		if got != "sonnet" {
			t.Fatalf("the alias and its resolved model were retried as different models: selected %q, want sonnet", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the resolved alias was not followed by a genuinely different model")
	}
}

func TestAssistantFallbackEffortFollowsTheNextModel(t *testing.T) {
	list := proto.LauncherModels{Models: []proto.AgentModel{{ID: "supports", Efforts: []string{"high", "max"}}, {ID: "limited", Efforts: []string{"low", "high"}}, {ID: "unknown"}}}
	for _, tc := range []struct {
		id, effort, want string
	}{
		{"supports", "max", "max"},
		{"limited", "max", effortAuto},
		{"unknown", "max", effortAuto},
		{"limited", effortAuto, effortAuto},
	} {
		got := assistantExecutionForModel(modelExecution{Effort: tc.effort, UseEffort: true}, list, tc.id)
		if got.Model != tc.id || got.Effort != tc.want || !got.UseEffort {
			t.Errorf("%s at %s: %+v, want effort %s", tc.id, tc.effort, got, tc.want)
		}
	}
}

func TestAssistantRecoveryStopsAfterBothModelsAndTheirRetries(t *testing.T) {
	f := cliTestBash(t)
	stubHandoverRecovery(t, f.n)
	script := `echo '{"type":"system","subtype":"init"}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
model=primary-model
case "$*" in *'--model fallback-model'*) model=fallback-model ;; esac
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default"},{"value":"primary-model","resolvedModel":"primary-model"},{"value":"fallback-model","resolvedModel":"fallback-model"}]}}}' ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
      printf '{"type":"stream_event","event":{"type":"message_start","message":{"model":"%s","usage":{"input_tokens":5}}},"parent_tool_use_id":null}\n' "$model"
      echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"API Error: safeguards flagged"}' ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	f.prepareRecoveryLauncher(t)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if got := strings.Count(f.file("user.jsonl"), `"type":"user"`); got != 2 {
		t.Fatalf("two safeguarded models made %d requests, want 2", got)
	}
	if p := f.proc(id); p == nil || p.model.Model != "fallback-model" || p.replyModel != "fallback-model" || p.busy {
		t.Fatalf("the exhausted recovery did not retain the final model and error state: %+v", p)
	}
}

// The model switch registers its replacement before it marks it busy and sends it the retry. The fixture's wait for
// the end of a turn must not take that gap for it, as the node does not (#3815): waiting on busy alone counted the
// requests while the fallback model had not been asked yet.
func TestCLIFixtureIdleWaitsOutTheModelSwitch(t *testing.T) {
	n := assistantNode(t)
	f := &cliFixture{n: n}
	const id = "11111111-2222-3333-4444-555555555555"
	replacement := &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: "fallback-model"}}
	replacement.inventory.Report(nil)
	n.procs[id] = replacement
	n.recoveries = map[string]*assistantTurnRecovery{id: {
		budget:   recoveryBudgetForTest(map[string]bool{"primary-model": true}, map[string]bool{"primary-model": true, "fallback-model": true}),
		proc:     replacement,
		schedule: activeRecoveryForTest(),
	}}
	if f.turnOver(id) {
		t.Fatal("the registered replacement, not yet busy, ended a turn its recovery still holds")
	}
	if sessions := n.assistantSessions(); len(sessions) != 1 || sessions[0].Status != proto.StatusWorking {
		t.Fatalf("the node publishes the model switch as %+v, want working", sessions)
	}
	n.mu.Lock()
	delete(n.recoveries, id) // finishAssistantRecovery ends the recovery before it clears busy
	n.mu.Unlock()
	if !f.turnOver(id) {
		t.Fatal("an idle process with no recovery did not end the turn")
	}
}

func TestAssistantStartupRetryKeepsItsRecovery(t *testing.T) {
	fakeClaudeHome(t, "read line\necho '{\"type\":\"system\",\"subtype\":\"init\"}'\nsleep 30\n")
	shortStartRetries(t, 300*time.Millisecond)
	claude := filepath.Join(os.Getenv("HOME"), "bin", "claude")
	moved := claude + ".installing"
	if err := os.Rename(claude, moved); err != nil {
		t.Fatal(err)
	}
	back := make(chan error, 1)
	// the install finishes half a second in, while the start is being retried
	time.AfterFunc(500*time.Millisecond, func() { back <- os.Rename(moved, claude) })
	n := codexTestNode(t)
	withFakeHub(t, n)
	const id = "11111111-2222-3333-4444-555555555555"
	cwd := t.TempDir()
	old := keptProc(t, n, id, "claude")
	old.launcher, old.cwd = "claude", cwd
	old.inventory.Report(nil)
	r := &assistantTurnRecovery{proc: old, schedule: activeRecoveryForTest()}
	n.recoveries = map[string]*assistantTurnRecovery{id: r}
	_, err := n.assistantSend(withAssistantRecovery(context.Background(), r, true), id, cwd, "claude", "retry", nil, "", "")
	if err := <-back; err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatalf("the launcher's internal startup retry failed: %v", err)
	}
	n.mu.Lock()
	current, recovery := n.procs[id], n.recoveries[id]
	n.mu.Unlock()
	if current == nil || !current.alive() {
		t.Fatal("the launcher retry did not leave a live process")
	}
	if recovery != r {
		n.stopAssistant(id)
		t.Fatal("the failed starter's exit watcher finalized the recovery before its replacement was delivered")
	}
	n.mu.Lock()
	follows := r.proc == current
	n.mu.Unlock()
	if !follows {
		n.stopAssistant(id)
		t.Fatal("the recovery still follows the starter that exited, not its replacement (#3495)")
	}
	n.stopAssistant(id)
}

func TestAssistantProcessExitClearsItsRecovery(t *testing.T) {
	f := cliTest(t)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init"}'
echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default"},{"value":"fallback-model"}]}}}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
    count=$(cat "$CLI_FAKE_DIR/attempts" 2>/dev/null || echo 0)
    count=$((count+1))
    echo "$count" > "$CLI_FAKE_DIR/attempts"
    if [ "$count" -eq 1 ]; then
      echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"API Error: 503 unavailable"}'
    else
      exit 0 # the recovered turn ends without any result event
    fi ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if got := strings.Count(f.file("user.jsonl"), `"type":"user"`); got != 1 {
		t.Fatalf("temporary failure was immediately replayed: %d sends", got)
	}
	f.n.stopAssistant(id)
	cliWait(t, "the exited process to publish its final state", func() bool {
		f.n.mu.Lock()
		defer f.n.mu.Unlock()
		return f.n.procs[id] == nil && f.n.recoveries[id] == nil
	})
}

func TestAssistantRecoveryKeepsSessionWorkingBetweenProcesses(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: "primary-model"}}
	p.inventory.Report(nil)
	n.procs[id] = p
	r := &assistantTurnRecovery{budget: recoveryBudgetForTest(map[string]bool{"primary-model": true}, map[string]bool{"primary-model": true})}
	n.recoveries = map[string]*assistantTurnRecovery{id: r}

	models := assistantRecoveryModels
	assistantRecoveryModels = func(*Node, *assistantProc, string) proto.LauncherModels {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}}}
	}
	send := assistantRecoverySend
	gap, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	assistantRecoverySend = func(_ context.Context, n *Node, p *assistantProc, _, _ string, _ modelExecution) error {
		n.mu.Lock()
		delete(n.procs, p.id) // the old process is gone; the replacement has not finished starting
		n.mu.Unlock()
		close(gap)
		<-release
		close(returned)
		return nil
	}
	t.Cleanup(func() { assistantRecoveryModels, assistantRecoverySend = models, send })
	if !n.recoverAssistantResult(p, true, "API Error: safeguards flagged") {
		t.Fatal("the failed turn did not enter recovery")
	}
	select {
	case <-gap:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery did not reach the process replacement gap")
	}
	sessions := n.assistantSessions()
	if len(sessions) != 1 || sessions[0].SessionID != id || sessions[0].Status != proto.StatusWorking {
		close(release)
		<-returned
		t.Fatalf("the recovery gap was published as a final non-working state: %+v", sessions)
	}
	n.mu.Lock()
	n.procs[id] = &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: "fallback-model"}}
	n.mu.Unlock()
	sessions = n.assistantSessions()
	if len(sessions) != 1 || sessions[0].Status != proto.StatusWorking {
		close(release)
		<-returned
		t.Fatalf("the registered replacement published Done before its message was delivered: %+v", sessions)
	}
	close(release)
	<-returned
}

func TestAssistantRecoveryCancelReleasesTheHeldTurn(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	p := &assistantProc{id: id, busy: true}
	n.procs[id] = p
	n.recoveries = map[string]*assistantTurnRecovery{id: {schedule: activeRecoveryForTest()}}
	n.cancelAssistantRecovery(id)
	p.mu.Lock()
	busy := p.busy
	p.mu.Unlock()
	if busy {
		t.Fatal("a newer message's failed send would leave the cancelled turn working forever")
	}
	if _, ok := n.recoveries[id]; ok {
		t.Fatal("the newer message did not cancel the old recovery")
	}
}

func TestAssistantRecoveryIgnoresAReplacedProcessCleanup(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	old, current := &assistantProc{id: id}, &assistantProc{id: id}
	n.procs[id] = current
	n.recoveries = map[string]*assistantTurnRecovery{id: {schedule: activeRecoveryForTest()}}
	n.clearAssistantRecovery(old, true)
	if n.recoveries[id] == nil {
		t.Fatal("a replaced process cleared its replacement's recovery")
	}
	n.clearAssistantRecovery(current, true)
	if n.recoveries[id] != nil {
		t.Fatal("the current process did not clear its completed recovery")
	}
}

func TestAssistantInterruptCancelsRecovery(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	n.recoveries = map[string]*assistantTurnRecovery{id: {schedule: activeRecoveryForTest()}}
	if err := n.assistantInterrupt(id); err != nil {
		t.Fatal(err)
	}
	if _, ok := n.recoveries[id]; ok {
		t.Fatal("an explicit Stop left a recovery able to restart the conversation")
	}
}

func TestAssistantFallbackNeverKillsUnknownOrRunningBackgroundTasks(t *testing.T) {
	for _, tc := range []struct {
		name     string
		observed bool
		tasks    []string
	}{
		{"unknown inventory", false, nil},
		{"running task", true, []string{"deploy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := assistantNode(t)
			const id = "11111111-2222-3333-4444-555555555555"
			p := &assistantProc{id: id, agent: "claude", launcher: "claude"}
			p.inventory.Report(tc.tasks)
			if !tc.observed {
				p.inventory.Invalidate()
			}
			n.procs[id] = p
			r := &assistantTurnRecovery{proc: p}
			n.recoveries = map[string]*assistantTurnRecovery{id: r}
			_, err := n.assistantSend(withAssistantRecovery(context.Background(), r, true), id, "", "claude", "retry", nil, "", "")
			if !errors.Is(err, errAssistantRecoveryTasks) {
				t.Fatalf("restart error = %v, want %v", err, errAssistantRecoveryTasks)
			}
			if n.procs[id] != p {
				t.Fatal("the old process was stopped without a proven empty background inventory")
			}
		})
	}
}

func TestCodexBackgroundInventoryRequiresAnExplicitDataList(t *testing.T) {
	for _, tc := range []struct {
		name     string
		result   map[string]any
		observed bool
	}{
		{"missing data", map[string]any{}, false},
		{"null data", map[string]any{"data": nil}, false},
		{"explicitly empty", map[string]any{"data": []any{}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			p, c, f := newFakeCodex(t, n, t.TempDir())
			p.id, c.threadID = testThread, testThread
			f.results["thread/backgroundTerminals/list"] = tc.result
			p.lastActive = time.Now().Add(-time.Hour)
			p.inventory.Report([]string{"old work"})
			n.procs[p.id] = p
			n.sweepAssistants(t.Context())
			if (n.procs[p.id] == nil) != tc.observed {
				t.Fatalf("release with observed empty inventory = %v", tc.observed)
			}
			p.mu.Lock()
			observed, _ := p.inventory.Evidence()
			tasks := len(p.inventory.Tasks())
			p.mu.Unlock()
			if observed != tc.observed || (observed && tasks != 0) {
				t.Fatalf("inventory observed=%v tasks=%d, want observed=%v and no tasks", observed, tasks, tc.observed)
			}
		})
	}
}

func TestAssistantHandoverKeepsTheDeliveredRecoveryTurnWorking(t *testing.T) {
	k := newAssistantKeeper()
	a, b := assistantNode(t), assistantNode(t)
	a.keeper, b.keeper = k, k
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude")
	p.busy = true
	r := &assistantTurnRecovery{budget: recoveryBudgetForTest(map[string]bool{"primary-model": true}, map[string]bool{"primary-model": true, "resolved-primary": true})}
	a.recoveries = map[string]*assistantTurnRecovery{id: r}
	a.handOverAssistants()
	if adopted := k.adopt(b); len(adopted) != 1 || adopted[0] != p {
		t.Fatalf("the running recovery turn was not handed over: %+v", adopted)
	}
	if b.recoveries[id] != r || !r.budget.RetrySpent("primary-model") || !r.budget.Excluded("resolved-primary") {
		t.Fatal("handover lost the recovery's per-model retry budget")
	}
	p.mu.Lock()
	busy := p.busy
	p.mu.Unlock()
	if !busy {
		t.Fatal("handover marked a delivered, still-running model turn idle")
	}
}

func TestAssistantSuccessBeforeAdoptionDoesNotMigrateRecovery(t *testing.T) {
	k := newAssistantKeeper()
	a, b := assistantNode(t), assistantNode(t)
	a.keeper, b.keeper = k, k
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude")
	p.busy = true
	r := &assistantTurnRecovery{}
	a.recoveries = map[string]*assistantTurnRecovery{id: r}
	a.handOverAssistants()
	a.clearAssistantRecovery(p, true) // success is recorded, but the result handler has not cleared busy yet
	if adopted := k.adopt(b); len(adopted) != 1 {
		t.Fatalf("the live conversation was not adopted: %+v", adopted)
	}
	p.mu.Lock()
	p.busy = false
	p.mu.Unlock()
	if b.recoveries[id] != nil {
		t.Fatal("adoption migrated a recovery whose successful result had already arrived")
	}
}

func TestAssistantSuccessOnTheOldNodeClearsTheAdoptedRecovery(t *testing.T) {
	k := newAssistantKeeper()
	a, b := assistantNode(t), assistantNode(t)
	a.keeper, b.keeper = k, k
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude")
	p.busy = true
	r := &assistantTurnRecovery{}
	a.recoveries = map[string]*assistantTurnRecovery{id: r}
	a.handOverAssistants()
	if adopted := k.adopt(b); len(adopted) != 1 {
		t.Fatalf("the live conversation was not adopted: %+v", adopted)
	}
	a.clearAssistantRecovery(p, true) // the result handler read the old owner before adoption
	p.mu.Lock()
	p.busy = false
	p.mu.Unlock()
	if b.recoveries[id] != nil {
		t.Fatal("a successful result on the old owner left the adopted session recovering forever")
	}
}

func TestAssistantResultOnTheOldNodeForwardsAfterAdoption(t *testing.T) {
	k := newAssistantKeeper()
	a, b := assistantNode(t), assistantNode(t)
	a.keeper, b.keeper = k, k
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude")
	p.launcher, p.model, p.busy = "claude", modelExecution{Model: "primary-model"}, true
	r := &assistantTurnRecovery{budget: recoveryBudgetForTest(map[string]bool{"primary-model": true}, map[string]bool{"primary-model": true})}
	a.recoveries = map[string]*assistantTurnRecovery{id: r}
	a.handOverAssistants()
	if adopted := k.adopt(b); len(adopted) != 1 {
		t.Fatalf("the live conversation was not adopted: %+v", adopted)
	}

	models := assistantRecoveryModels
	assistantRecoveryModels = func(*Node, *assistantProc, string) proto.LauncherModels {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}}}
	}
	send := assistantRecoverySend
	selected := make(chan string, 1)
	assistantRecoverySend = func(_ context.Context, _ *Node, _ *assistantProc, _, _ string, execution modelExecution) error {
		selected <- execution.Model
		return nil
	}
	t.Cleanup(func() { assistantRecoveryModels, assistantRecoverySend = models, send })
	if !a.recoverAssistantResult(p, true, "API Error: safeguards flagged") {
		t.Fatal("a result that read the old owner was not forwarded after adoption")
	}
	select {
	case got := <-selected:
		if got != "fallback-model" {
			t.Fatalf("the forwarded result lost its recovery budget: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the old owner's delayed result did not resume on the new Node")
	}
}

func TestAssistantRecoveryCannotRestartOnTheOldNodeAfterHandover(t *testing.T) {
	k := newAssistantKeeper()
	a, b := assistantNode(t), assistantNode(t)
	a.keeper, b.keeper = k, k
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude")
	p.launcher, p.model = "claude", modelExecution{Model: "primary-model"}
	r := &assistantTurnRecovery{budget: recoveryBudgetForTest(map[string]bool{}, map[string]bool{"primary-model": true})}
	a.recoveries = map[string]*assistantTurnRecovery{id: r}

	stubHandoverRecovery(t, a, b)
	entered, release, handed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var released atomic.Bool
	releaseSend := func() {
		if released.CompareAndSwap(false, true) {
			close(release)
		}
	}
	t.Cleanup(releaseSend)
	var spawned atomic.Int32
	assistantRecoverySend = func(_ context.Context, n *Node, p *assistantProc, _, _ string, _ modelExecution) error {
		close(entered)
		<-release // the connection starts handing over before this send enters assistantSend's session lock
		defer n.typing.lock(p.id)()
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.recoveries[p.id] == r && n.procs[p.id] == nil {
			n.procs[p.id] = &assistantProc{id: p.id, agent: "claude", launcher: "claude"}
			spawned.Add(1)
		}
		return nil
	}
	if !a.recoverAssistantResult(p, true, "API Error: safeguards flagged") {
		t.Fatal("the failed turn did not enter recovery")
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery did not reach the send")
	}
	go func() {
		a.handOverAssistants()
		close(handed)
	}()
	select {
	case <-handed: // an implementation that does not wait for the active send
	case <-time.After(50 * time.Millisecond):
	}
	releaseSend()
	select {
	case <-handed:
	case <-time.After(2 * time.Second):
		t.Fatal("handover did not finish after the active send returned")
	}
	// Adoption clears the old recovery map. Join the sender first so it cannot hide an old-node restart.
	waitHandoverRecovery(t, a, r)
	if adopted := k.adopt(b); len(adopted) != 1 || adopted[0] != p {
		t.Fatalf("the live conversation was not handed over: %+v", adopted)
	}
	if spawned.Load() != 0 {
		t.Fatal("the ended connection's Node started a replacement process after the new Node took over")
	}
	a.mu.Lock()
	left := len(a.procs)
	a.mu.Unlock()
	if left != 0 {
		t.Fatal("the old Node retained a process after handover")
	}
	if b.recoveries[id] != r {
		t.Fatal("the new Node did not retain the handed-over recovery")
	}
}

func TestAssistantPendingFailureUsesTheReplacementProcess(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	old := &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: "primary-model"}}
	old.inventory.Report(nil)
	n.procs[id] = old
	r := &assistantTurnRecovery{budget: recoveryBudgetForTest(map[string]bool{"primary-model": true}, map[string]bool{"primary-model": true}), schedule: activeRecoveryForTest()}
	n.recoveries = map[string]*assistantTurnRecovery{id: r}

	models := assistantRecoveryModels
	assistantRecoveryModels = func(*Node, *assistantProc, string) proto.LauncherModels {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}, {ID: "second-fallback"}}}
	}
	send := assistantRecoverySend
	var calls atomic.Int32
	assistantRecoverySend = func(_ context.Context, n *Node, p *assistantProc, _, _ string, execution modelExecution) error {
		call := calls.Add(1)
		if call == 1 {
			replacement := &assistantProc{id: p.id, agent: "claude", launcher: p.launcher, model: execution, busy: true}
			replacement.inventory.Report(nil)
			n.mu.Lock()
			n.procs[p.id] = replacement
			n.mu.Unlock()
			// The replacement's first result arrives before its recovery send has returned.
			n.recoverAssistantResult(replacement, true, "API Error: safeguards flagged")
		}
		return nil
	}
	t.Cleanup(func() {
		waitWithin(t, 2*time.Second, "recovery workers finish", func() bool {
			n.mu.Lock()
			defer n.mu.Unlock()
			r := n.recoveries[id]
			return r == nil || !r.schedule.Active()
		})
		assistantRecoveryModels, assistantRecoverySend = models, send
	})
	n.runAssistantRecovery(old, r, "claude", old.cwd, old.model, "primary-model", false)
	waitWithin(t, 2*time.Second, "the replacement's recovery send", func() bool { return calls.Load() >= 2 })
	if got := calls.Load(); got != 2 {
		t.Fatalf("the replacement's pending failure was dropped: %d recovery send(s), want 2", got)
	}
}

// A task's explicit execution choice keeps the same-model retry, then surfaces the error without a model switch.
func TestTaskExecutionEachTurnCanRetryWithoutModelFallback(t *testing.T) {
	f := cliTest(t)
	retryResult := filepath.Join(f.dir, "retry-result")
	t.Setenv("CLI_FAKE_RETRY_RESULT_GATE", retryResult)
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", "claude"), []byte("#!/bin/sh\n"+claudeLikeCLI), 0700); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	execution := modelExecution{Strict: true}
	var id string
	var process *assistantProc
	for turn := 1; turn <= 3; turn++ {
		// Every turn and its retry receive the same transient failure from the fake process.
		if err := os.WriteFile(filepath.Join(f.dir, "attempts"), []byte("0\n"), 0600); err != nil {
			t.Fatal(err)
		}
		// Only an authenticated owner input may retry a live 5xx on this process.
		ctx, _ := withOwnerDelivery(t.Context())
		next, err := f.n.assistantSend(ctx, id, cwd, "claude", "task request", nil, "", "", execution)
		if err != nil || (id != "" && next != id) {
			t.Fatalf("send turn %d: previous=%q next=%q error=%v", turn, id, next, err)
		}
		id = next
		cliWait(t, "the same-model retry", func() bool {
			return strings.Count(f.file("user.jsonl"), `"type":"user"`) >= 2*turn
		})
		// Exercise result handling after the recovery send returns. Early results take the pending-failure path.
		cliWait(t, "the recovery send to return", func() bool {
			f.n.mu.Lock()
			defer f.n.mu.Unlock()
			recovery := f.n.recoveries[id]
			return recovery != nil && !recovery.schedule.Active()
		})
		if err := os.WriteFile(retryResult, nil, 0600); err != nil {
			t.Fatal(err)
		}
		f.idle(t, id)
		if err := os.Remove(retryResult); err != nil {
			t.Fatal(err)
		}
		if count := strings.Count(f.file("user.jsonl"), `"type":"user"`); count != 2*turn {
			t.Fatalf("turn %d ended after %d total attempts, want %d", turn, count, 2*turn)
		}
		p := f.proc(id)
		if p == nil {
			t.Fatalf("turn %d lost its process", turn)
		}
		if turn == 1 {
			process = p
		} else if p != process {
			t.Fatalf("turn %d replaced the process", turn)
		}
		p.mu.Lock()
		model, failure, recovery := p.model, p.turnError, p.turnRecovery
		p.mu.Unlock()
		if !model.Strict || model.Model == "fallback-model" || !strings.Contains(failure, "503") {
			t.Errorf("turn %d ended with model %+v and error %q", turn, model, failure)
		}
		if recovery != nil {
			t.Errorf("turn %d left its exhausted recovery on the idle process", turn)
		}
		rows := f.n.assistantSessions()
		if len(rows) != 1 || rows[0].SessionID != id || rows[0].TurnErrorKind != proto.TurnErrorUser || !strings.Contains(rows[0].TurnError, "503") {
			t.Fatalf("turn %d exposed a failure for generic continuation: %+v", turn, rows)
		}
	}
	if strings.Contains(f.file("cli-argv"), "--model fallback-model") {
		t.Fatal("task silently changed models")
	}
	params, err := json.Marshal(map[string]string{"session_id": id, "client_msg_id": "model-retry:" + id + ":1:1", "text": "Continue"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.n.handle(t.Context(), "assistant.send", params); !errors.Is(err, errAssistantRecoveryCancelled) {
		t.Fatalf("stale manager continuation was not refused: %v", err)
	}
	if count := strings.Count(f.file("user.jsonl"), `"type":"user"`); count != 6 {
		t.Fatalf("stale manager continuation reached the conversation: %d total sends", count)
	}
}

// prepareRecoveryLauncher runs model selection checks before the retry. Recovery
// can only reuse a settled forwarding probe from the same launcher configuration.
func (f *cliFixture) prepareRecoveryLauncher(t *testing.T) {
	t.Helper()
	for _, name := range []string{fakeClaudeRC(os.Getenv("SHELL")), filepath.Join("bin", "claude")} {
		settleFile(t, filepath.Join(os.Getenv("HOME"), name))
	}
	if _, err := f.n.keptProbe(t.Context(), "claude", "--model", modelCheckProbe); err != nil {
		t.Fatal(err)
	}
}

// recoveryBudgetForTest sets up a turn after earlier attempts without starting their processes.
func recoveryBudgetForTest(retried, used map[string]bool, tried ...string) assistantrt.RecoveryBudget {
	var budget assistantrt.RecoveryBudget
	for model, spent := range retried {
		if spent {
			budget.SkipRetry(model)
		}
	}
	for model, excluded := range used {
		if excluded {
			budget.Exclude(model)
		}
	}
	for _, model := range tried {
		budget.RecordModel(model)
	}
	return budget
}
