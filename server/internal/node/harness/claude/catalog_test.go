package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func catalogFixture(t *testing.T, config func(*Config)) fixture {
	return connect(t, func(c *Config) {
		c.Launchers = func(string, string) []LauncherSpec {
			return []LauncherSpec{{Name: "wrapped", Binary: "launcher", Model: "sonnet", CatalogOnly: true, Catalog: []proto.ProviderModel{
				{ID: "sonnet", ContextWindow: 512000, MaxOutputTokens: 32000, Efforts: []string{"high"}},
				{ID: "example-long", ContextWindow: 936000, MaxOutputTokens: 32000, NoEffort: true},
				{ID: "example-wide", ContextWindow: 1000000, MaxOutputTokens: 64000},
			}}}
		}
		if config != nil {
			config(c)
		}
	})
}

// The rows of the /model menu, in the CLI's order: "default" is the account's, once even when it is the configured model
// too, a row without a name for --model is none, and a CLI that sends no menu is told apart from an empty one.
func TestModelMenuOfInitialize(t *testing.T) {
	got, err := decodeModelCatalog([]byte(`{"commands":[],"models":[
		{"value":"default","resolvedModel":"claude-opus-5-5[1m]","displayName":"Default (recommended)","supportedEffortLevels":["max","low","ultra","high"]},
		{"value":"","displayName":"nameless"},
		{"value":"default","resolvedModel":"default","displayName":"default"},
		{"value":"gateway/model-a","resolvedModel":"gateway/model-a","description":"From gateway"}]}`))
	want := []proto.AgentModel{
		{ID: "default", Name: "Default (recommended)", Resolved: "claude-opus-5-5[1m]", Default: true, Efforts: []string{"low", "high", "max", "ultra"}},
		{ID: "gateway/model-a", Name: "gateway/model-a", Description: "From gateway"},
	}
	if a, b := mustJSON(t, got), mustJSON(t, want); err != nil || a != b {
		t.Fatalf("menu = %s, %v; want %s", a, err, b)
	}
	for raw, none := range map[string]bool{`{"commands":[]}`: true, `{"models":[]}`: false} {
		if got, err := decodeModelCatalog([]byte(raw)); err != nil || len(got) != 0 || (got == nil) != none {
			t.Errorf("%s = %v, %v", raw, got, err)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestClosedCatalogAdmissionAndUsage(t *testing.T) {
	f := catalogFixture(t, nil)
	var list proto.LauncherModels
	f.call(t, "launchers.models", map[string]any{"launcher": "wrapped", "refresh": true}, &list)
	if len(list.Models) != 3 || len(list.Models[1].Efforts) > 0 || !strings.Contains(list.Models[2].Description, "64000") {
		t.Fatalf("%+v", list)
	}
	for _, args := range []map[string]any{
		{"model": "other"}, {"model": "example-long", "effort": "high"}, {"model": "example-wide[1m]"},
	} {
		args["launcher"] = "wrapped"
		args["cwd"] = t.TempDir()
		if err := f.peer.Call(f.ctx, "session.start", args, nil); err == nil {
			t.Fatal("unlisted selection accepted")
		}
	}
	child := f.start(t, "hello", nil)
	_ = take(t, f.ctx, child.received)
	child.emit(t, `{"type":"assistant","message":{"content":[{"type":"text","text":"final"},{"type":"redacted_thinking"}]}}`,
		`{"type":"result","result":"","modelUsage":{"sonnet":{"contextWindow":1000000,"maxOutputTokens":32000}}}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"context_window":512000`))
	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)
	count := 0
	for _, it := range pg.Items {
		if it.Role == "assistant" && it.Text == "final" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("answer count %d", count)
	}
}

func TestCheckUsesFinalVisibleText(t *testing.T) {
	f := catalogFixture(t, nil)
	for _, tc := range []struct{ assistant, result, want string }{
		{`[{"type":"text","text":"earlier"},{"type":"text","text":"answer"},{"type":"redacted_thinking"}]`, "", "answer"},
		{`[{"type":"text","text":"visible"}]`, "other", "visible"},
		{`[{"type":"thinking","thinking":"not public"}]`, "fallback", "fallback"},
	} {
		var res checkResult
		done := make(chan error, 1)
		dir := t.TempDir()
		go func() {
			done <- f.peer.Call(f.ctx, "launchers.check", map[string]any{"cwd": dir, "launcher": "wrapped", "prompt": "hello"}, &res)
		}()
		c := take(t, f.ctx, f.process)
		_ = take(t, f.ctx, c.received)
		c.emit(t, summarizingInit, `{"type":"assistant","message":{"content":`+tc.assistant+`}}`, `{"type":"result","result":"`+tc.result+`"}`)
		if err := take(t, f.ctx, done); err != nil || !res.OK || res.Answer != tc.want {
			t.Fatalf("%v %+v", err, res)
		}
		if len(c.asks) != 0 {
			t.Fatalf("a check, whose context nobody sees, was asked for it: %s", <-c.asks)
		}
	}
}

func TestRestrictedRetryStartsCleanOnce(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "launcher-environment.json"), []byte(`{"wrapped":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["policy_conflict"],"entity_patterns":["entity=([^ ]+)"],"max_retries":1}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	f := catalogFixture(t, func(c *Config) { c.State = filepath.Join(root, "companions", "claude.json") })
	original := f.start(t, "inspect https://example.test/docs/important123", nil)
	_ = take(t, f.ctx, original.received)
	original.emit(t, summarizingInit)
	original.summarize(t, f.ctx, 215_400, 400_000, 367_000)
	waitRow(t, f, func(row proto.Session) bool { return contextpolicy.Project(row).State == contextpolicy.Effective })
	failure := `{"type":"result","is_error":true,"result":"policy_conflict entity=https://example.test/docs/important123"}`
	original.emit(t, failure)
	retry := take(t, f.ctx, f.process)
	msg := take(t, f.ctx, retry.received)
	// The clean conversation holds nothing of what the failed one had filled.
	waitRow(t, f, func(row proto.Session) bool {
		return contextpolicy.Native(row).NativeThread != sid && contextpolicy.Project(row).State == contextpolicy.AwaitingConfirmation
	})
	if !json.Valid(msg) || bytes.Contains(msg, []byte("https://example.test/docs/important123")) || strings.Contains(strings.Join(retry.spec.Args, " "), "--resume") {
		t.Fatal("unsafe retry")
	}
	retry.emit(t, failure)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"claude_turn_failed"`))
}

func TestIsolatedTranscriptAndRecoverySafety(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "harness-homes", "example")
	p := filepath.Join(dir, "projects", "repo")
	if err := os.MkdirAll(p, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"wrapped": map[string]any{"env": map[string]string{"CLAUDE_CONFIG_DIR": dir}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "launcher-environment.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	r := &Runtime{cfg: Config{State: filepath.Join(root, "companions", "claude.json"), Transcript: func(string) string { t.Fatal("personal lookup"); return "" }}}
	s := &session{launch: launch{Isolated: true, ID: sid, Launcher: "wrapped"}}
	if got := r.transcriptPath(s); got != "" {
		t.Fatal(got)
	}
	path := filepath.Join(p, sid+".jsonl")
	if err = os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := r.transcriptPath(s); got != path {
		t.Fatalf("wrong transcript %s", got)
	}
	s.launch.Launcher = "missing"
	if got := r.transcriptPath(s); got != "" {
		t.Fatal(got)
	}
}

func TestRestrictedRetryStopsAfterToolUse(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "launcher-environment.json"), []byte(`{"wrapped":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["policy_conflict"],"entity_patterns":["entity=([^ ]+)"]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	f := catalogFixture(t, func(c *Config) { c.State = filepath.Join(root, "companions", "claude.json") })
	original := f.start(t, "inspect document", nil)
	_ = take(t, f.ctx, original.received)
	original.emit(t, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t","name":"Read","input":{}}]}}`, `{"type":"result","is_error":true,"result":"policy_conflict entity=https://example.test/docs/important123"}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"claude_turn_failed"`))
	if len(f.process) != 0 {
		t.Fatal("tool replay")
	}
}

func TestNoEffortCatalogModelRejectsExplicitEffortWithClearMessageAndAllowsEmptyOrAuto(t *testing.T) {
	t.Parallel()
	f := catalogFixture(t, nil)
	_ = take(t, f.ctx, f.hello)

	// Explicit effort on a no_effort=true model is rejected early with an actionable message and no child spawn.
	var coded *rpc.Error
	err := f.peer.Call(f.ctx, "session.start", map[string]any{
		"session_id": sid, "launcher": "wrapped", "cwd": t.TempDir(), "model": "example-long", "effort": "high",
	}, nil)
	if !errors.As(err, &coded) || coded.Code != "invalid_effort" || !strings.Contains(coded.Message, "example-long") || !strings.Contains(coded.Message, "does not support effort") {
		t.Fatalf("no_effort start rejection = %v", err)
	}
	if len(f.process) != 0 {
		t.Fatal("invalid effort spawned a child process")
	}

	// Empty effort and "auto" effort are both accepted for no_effort=true models without passing --effort.
	for i, effort := range []string{"", "auto"} {
		id := fmtID(i + 1)
		if err := f.peer.Call(f.ctx, "session.start", map[string]any{
			"session_id": id, "launcher": "wrapped", "cwd": t.TempDir(), "model": "example-long", "effort": effort, "text": "hi",
		}, nil); err != nil {
			t.Fatalf("effort %q rejected: %v", effort, err)
		}
		child := take(t, f.ctx, f.process)
		_ = take(t, f.ctx, child.received)
		if strings.Contains(strings.Join(child.spec.Args, " "), "--effort") {
			t.Fatalf("no_effort model received --effort flag: %v", child.spec.Args)
		}
		// Live mode change with explicit effort on no_effort model fails with clear message.
		err = f.peer.Call(f.ctx, "session.modes", map[string]any{"session_id": id, "effort": "high"}, nil)
		if !errors.As(err, &coded) || coded.Code != "invalid_effort" || !strings.Contains(coded.Message, "example-long") {
			t.Fatalf("no_effort modes rejection = %v", err)
		}
		// Closing the session and trying to resume with explicit effort also fails cleanly before opening a worker.
		f.call(t, "session.close", map[string]any{"session_id": id}, nil)
		err = f.peer.Call(f.ctx, "session.resume", map[string]any{"resume_session_id": id, "effort": "high"}, nil)
		if !errors.As(err, &coded) || coded.Code != "invalid_effort" || !strings.Contains(coded.Message, "example-long") {
			t.Fatalf("no_effort offline resume rejection = %v", err)
		}
	}
}

func TestLiveClaudeTurn403QuotaSetsUsageLimitAndResetOnRow(t *testing.T) {
	t.Parallel()
	f := catalogFixture(t, nil)
	_ = take(t, f.ctx, f.hello)
	child := f.start(t, "hello", nil)
	_ = take(t, f.ctx, child.received)
	child.emit(t, `{"type":"result","is_error":true,"result":"HTTP 403 当前模型的24 小时额度已经用完，额度将在 2026-12-18 09:30:00 恢复"}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"turn_error_kind":"usage_limit"`, `"2026-12-18T01:30:00Z"`, `"claude_turn_failed"`))
}

func fmtID(n int) string {
	return "a1234567-1234-4234-8234-123456789ab" + string(rune('0'+n))
}
