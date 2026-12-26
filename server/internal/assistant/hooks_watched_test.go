package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
)

// stuckCommand records each command hook's run, which stays at work until release is closed.
type stuckCommand struct {
	ran     chan hookwire.Invocation
	release chan struct{}
}

func (c stuckCommand) RunCommand(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (eval.CommandResult, error) {
	c.ran <- in
	<-c.release
	return eval.CommandResult{ExitCode: 1}, nil
}

// A step of a computer's update reaches the NodeUpgrade rules with its error free of credentials, and the update waits
// for none of it: not for the rules to be read, nor for one at work. The owner's brake holds it back.
func TestNodeUpgradeReachesItsRulesAndWaitsForNone(t *testing.T) {
	s := managerWithNodes(t)
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hooks", "upgrade.json"), []byte(
		`{"version":1,"hooks":[{"id":"log","event":"NodeUpgrade","handler":{"type":"command","command":["log"],"timeout_ms":60000}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := stuckCommand{make(chan hookwire.Invocation, 4), make(chan struct{})}
	t.Cleanup(func() { close(runner.release) })
	answer := make(chan struct{})
	s.lifecycleHooks = hookengine.New(hookengine.Dependencies{Home: home, Commands: runner,
		Rules: func(context.Context, hookwire.Invocation) []hookwire.RuleConfig { <-answer; return nil }})
	step := hookwire.NodeUpgradePayload{State: "failed", Version: "v2", Error: "install failed: password=hunter2\nsee the log"}
	done := make(chan struct{})
	go func() { s.NodeUpgraded("box", step); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the update waited for the hooks")
	}
	close(answer)
	select {
	case in := <-runner.ran:
		var got hookwire.NodeUpgradePayload
		if err := json.Unmarshal(in.Payload, &got); err != nil {
			t.Fatal(err)
		}
		if in.Event != hookwire.NodeUpgrade || in.Plane != hookwire.Manager || in.Session.MachineID != "box" || got.State != "failed" ||
			got.Version != "v2" || strings.Contains(got.Error, "hunter2") || !strings.Contains(got.Error, redactedMark) || strings.Contains(got.Error, "\n") {
			t.Fatalf("%+v %+v", in, got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the rule never heard of it")
	}

	body, _ := json.Marshal(assistantwire.WiringPauseRequest{Target: assistantwire.WiringPauseAllHooks, Paused: new(true)})
	if w := serve(s, http.MethodPost, "/api/v1/assistant/wiring/pause", string(body)); w.Code != http.StatusOK {
		t.Fatalf("pause: %d %s", w.Code, w.Body)
	}
	s.NodeUpgraded("box", step)
	select {
	case in := <-runner.ran:
		t.Fatalf("under the brake: %+v", in)
	case <-time.After(200 * time.Millisecond):
	}
}
