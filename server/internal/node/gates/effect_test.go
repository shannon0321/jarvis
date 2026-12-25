package gates

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var testEffects = []proto.EffectCommand{
	{Action: "merge", Words: []string{"gh", "pr", "merge"}},
	{Action: "push", Words: []string{"git", "push"}, Branches: []string{"main"}},
	{Action: "deploy-production", Words: []string{"./scripts/release.sh"}},
}

func TestEffectCallsFindsConfiguredCommands(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string]string{
		"gh pr merge 12 --squash":               "merge",
		"cd repo && gh pr merge 12":             "merge",
		"env GH_HOST=example.com gh pr merge 3": "merge",
		"bash -c 'gh pr merge 3'":               "merge",
		"git -C /work/app push origin main":     "push",
		"git push origin HEAD:main":             "push",
		"git push":                              "push",
		"/work/app/scripts/release.sh v2":       "deploy-production",
		"git push origin feature":               "",
		"git log --grep push":                   "",
		"echo gh pr merge":                      "",
		"gh pr view 12":                         "",
		"go test ./...":                         "",
	} {
		calls, refusal := EffectCalls(cmd, testEffects)
		got := ""
		if len(calls) == 1 {
			got = calls[0].Action
		}
		if refusal != "" || len(calls) > 1 || got != want {
			t.Errorf("%q: calls %v, refusal %q; want %q", cmd, calls, refusal, want)
		}
	}
	for _, cmd := range []string{"$(which gh) pr merge 3", "cat <<EOF\ngh pr merge 1\nEOF"} {
		if calls, refusal := EffectCalls(cmd, testEffects); refusal == "" || calls != nil {
			t.Errorf("%q was not refused: %v", cmd, calls)
		}
	}
}

type effectFakes struct {
	mu      sync.Mutex
	checks  []proto.EffectCheck
	verdict proto.EffectVerdict
	err     error
}

func (f *effectFakes) check(_ context.Context, c proto.EffectCheck) (proto.EffectVerdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks = append(f.checks, c)
	return f.verdict, f.err
}

type fakeBroker struct{}

func (fakeBroker) Open(b proto.EffectBroker) (string, error) { return "http://127.0.0.1:1/key", nil }

func bashCall(t *testing.T, command string) hookwire.Invocation {
	t.Helper()
	input, _ := json.Marshal(map[string]string{"command": command, "description": "run it"})
	raw, _ := json.Marshal(hookwire.ToolPayload{ToolName: "Bash", ToolInput: input})
	return hookwire.Invocation{Event: hookwire.PreToolCall, Session: hookwire.SessionContext{SessionID: "worker-1"}, Payload: raw}
}

func TestEffectGateAsksTheManagerEveryTime(t *testing.T) {
	t.Parallel()
	f := &effectFakes{verdict: proto.EffectVerdict{Allow: true}}
	g := New(Dependencies{EffectCommands: func(context.Context) []proto.EffectCommand { return testEffects }, EffectCheck: f.check, Broker: fakeBroker{}})
	for range 2 {
		if d, err := g.effect(t.Context(), bashCall(t, "gh pr merge 12")); err != nil || d.Action != hookwire.Pass {
			t.Fatalf("allowed merge: %+v, %v", d, err)
		}
	}
	if d, _ := g.effect(t.Context(), bashCall(t, "go test ./...")); d.Action != hookwire.Pass || len(f.checks) != 2 {
		t.Fatalf("an ordinary command asked the manager, or an allow was cached: %+v, %d checks", d, len(f.checks))
	}
	if c := f.checks[0]; c.SessionID != "worker-1" || c.Action != "merge" || !slices.Equal(c.Words, []string{"gh", "pr", "merge"}) {
		t.Fatalf("check = %+v", f.checks[0])
	}

	f.verdict = proto.EffectVerdict{Reason: "todo_a must be accepted by review first."}
	if d, _ := g.effect(t.Context(), bashCall(t, "gh pr merge 12")); d.Action != hookwire.Deny || d.Reason != f.verdict.Reason {
		t.Fatalf("refused merge: %+v", d)
	}
	f.verdict, f.err = proto.EffectVerdict{Allow: true}, errors.New("manager unreachable")
	if d, _ := g.effect(t.Context(), bashCall(t, "gh pr merge 12")); d.Action != hookwire.Deny || !strings.Contains(d.Reason, "manager unreachable") {
		t.Fatalf("a failed check let the command go: %+v", d)
	}
	if d, _ := g.effect(t.Context(), bashCall(t, "$(which gh) pr merge 3")); d.Action != hookwire.Deny {
		t.Fatalf("an unreadable effect command went: %+v", d)
	}

	f.err = nil
	f.verdict = proto.EffectVerdict{Allow: true, Broker: &proto.EffectBroker{BaseEnv: "DEPLOY_API", URL: "https://deploy.example.com"}}
	d, _ := g.effect(t.Context(), bashCall(t, "./scripts/release.sh v2"))
	var tool hookwire.ToolPayload
	var input map[string]string
	if d.Action != hookwire.TransformPayload || json.Unmarshal(d.TransformPayload, &tool) != nil || json.Unmarshal(tool.ToolInput, &input) != nil ||
		input["command"] != "export DEPLOY_API='http://127.0.0.1:1/key'; ./scripts/release.sh v2" || input["description"] != "run it" {
		t.Fatalf("brokered command: %+v, input %v", d, input)
	}
	none := New(Dependencies{EffectCommands: func(context.Context) []proto.EffectCommand { return nil }, EffectCheck: f.check})
	if d, _ := none.effect(t.Context(), bashCall(t, "gh pr merge 12")); d.Action != hookwire.Pass {
		t.Fatalf("an unconfigured gate held a command: %+v", d)
	}
}

func TestBrokerCarriesTheCredentialOnlyWhileItsAddressIsOpen(t *testing.T) {
	t.Parallel()
	var got http.Header
	var path string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, path = r.Header.Clone(), r.URL.Path
		w.WriteHeader(http.StatusAccepted)
	}))
	defer api.Close()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	b := NewBroker(BrokerDeps{Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }})
	b.mu.Lock()
	key, err := b.addLocked(proto.EffectBroker{BaseEnv: "DEPLOY_API", URL: api.URL + "/v1", Auth: proto.GateAuth{Header: "Authorization", Value: "Bearer ${TOKEN}"},
		Env: map[string]string{"TOKEN": "test-credential"}})
	b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	call := func(target string) int {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer agent-own")
		req.Header.Set("Cookie", "a=b")
		rec := httptest.NewRecorder()
		b.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := call("/" + key + "/deployments"); code != http.StatusAccepted || got.Get("Authorization") != "Bearer test-credential" ||
		got.Get("Cookie") != "" || path != "/v1/deployments" {
		t.Fatalf("forwarded %d with %v to %s", code, got, path)
	}
	if code := call("/unknown/deployments"); code != http.StatusForbidden {
		t.Fatalf("an unknown address answered %d", code)
	}
	mu.Lock()
	now = now.Add(BrokerFor + time.Second)
	mu.Unlock()
	if code := call("/" + key + "/deployments"); code != http.StatusForbidden {
		t.Fatalf("an expired address answered %d", code)
	}
	if _, err := b.addLocked(proto.EffectBroker{URL: "file:///etc"}); err == nil {
		t.Fatal("a non-http broker URL was accepted")
	}
}
