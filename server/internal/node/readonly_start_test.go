package node

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReadOnlyCodexArgumentsRejectConflicts(t *testing.T) {
	n, _ := startNode(t)
	for _, args := range [][]string{
		{"--full-auto"}, {"--dangerously-bypass-approvals-and-sandbox"}, {"--yolo"}, {"--approve-for-me"},
		{"--sandbox", "workspace-write"}, {"--sandbox=workspace-write"},
		{"-s", "workspace-write"}, {"-sworkspace-write"}, {"-s=workspace-write"},
		{"--ask-for-approval", "never"}, {"--ask-for-approval=never"},
		{"-a", "never"}, {"-anever"}, {"-a=never"},
	} {
		t.Run(args[0], func(t *testing.T) {
			argv := append([]string{"codex"}, args...)
			original := slices.Clone(argv)
			if _, err := n.codexReadonlyArgs("codex", argv, "plan"); err == nil {
				t.Fatalf("read-only start accepted conflicting arguments: %q", argv)
			} else if code, data := refusalOf(t, err); code != "readonly_unsupported" || data["delivered"] != deliveredNone {
				t.Fatalf("conflict: %v (%v)", err, data)
			}
			if !slices.Equal(argv, original) {
				t.Fatalf("validation changed launcher arguments: %q", argv)
			}
			for _, mode := range []string{"", "default", "acceptEdits", "bypassPermissions"} {
				got, err := n.codexReadonlyArgs("codex", argv, mode)
				if err != nil || !slices.Equal(got, original) {
					t.Fatalf("mode %q changed launcher arguments: %q (%v)", mode, got, err)
				}
			}
		})
	}
}

func TestReadOnlyTerminalStartRefusesUnsupportedLaunchers(t *testing.T) {
	withCodexLaunchers(t, map[string][]string{"code-alias": {"codex", "--full-auto"}})
	n, hh := startNode(t)
	n.setManaged([]proto.ManagedLauncher{{Name: "managed-codex", Agent: "codex", Args: []string{"--full-auto"}}})
	for _, tc := range []struct{ launcher, agent string }{
		{"code-alias", ""}, {"managed-codex", ""}, {"wrapper", "codex"},
	} {
		t.Run(tc.launcher, func(t *testing.T) {
			_, err := n.start(context.Background(), t.TempDir(), tc.launcher, "Inspect the project", "", "", "plan", "", "", "", tc.agent)
			if code, data := refusalOf(t, err); code != "readonly_unsupported" || data["delivered"] != deliveredNone {
				t.Fatalf("start: %v (%v)", err, data)
			}
		})
	}
	if hh.asked() != 0 {
		t.Fatalf("a refused start reached herdr %d times", hh.asked())
	}
}

func TestReadOnlyCodexResumeRefusesConflictingLauncherBeforeOpeningATab(t *testing.T) {
	withCodexLaunchers(t, map[string][]string{"code-alias": {"codex", "--full-auto"}})
	n, host, cwd := codexHistoryNode(t)
	listSessions(t, n)
	host.reset()
	_, err := n.start(context.Background(), cwd, "code-alias", "Inspect the project", startThread, "", "plan", "", "", "", "")
	if code, data := refusalOf(t, err); code != "readonly_unsupported" || data["delivered"] != deliveredNone {
		t.Fatalf("resume: %v (%v)", err, data)
	}
	if got := host.trace("workspace.list", "tab.create", "pane.send_input"); len(got) != 0 {
		t.Fatalf("refused resume reached the terminal: %v", got)
	}
}

func TestReadOnlyCodexLiveResumeWithoutLocalRollout(t *testing.T) {
	n, hh := startNode(t)
	cwd := t.TempDir()
	n.mu.Lock()
	n.agents[startThread] = host.Agent{Agent: "codex", Cwd: cwd, PaneID: "w1:p1", AgentStatus: proto.StatusIdle}
	n.mu.Unlock()
	if path := n.codexPath(startThread); path != "" {
		t.Fatalf("fixture unexpectedly has a local rollout: %q", path)
	}
	_, err := n.start(context.Background(), cwd, "codex", "Inspect the project", startThread, "", "plan", "", "", "", "")
	if code, data := refusalOf(t, err); code != "readonly_unsupported" || data["delivered"] != deliveredNone {
		t.Fatalf("live resume: %v (%v)", err, data)
	}
	if hh.asked() != 0 {
		t.Fatal("a refused live resume created a workspace")
	}
}

func TestReadOnlyCodexArgumentsKeepOptionValues(t *testing.T) {
	n, _ := startNode(t)
	argv := []string{"codex", "--model", "-sample", "--config", "model_reasoning_effort=low"}
	want := append(slices.Clone(argv), "--sandbox", "read-only", "--ask-for-approval", "never")
	got, err := n.codexReadonlyArgs("codex", argv, "plan")
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("a model value was treated as a permission flag: %q (%v)", got, err)
	}
	n.setManaged([]proto.ManagedLauncher{{Name: "managed-codex", Agent: "codex", Args: []string{"--model", "-sample"}}})
	wrapper := []string{n.bin, "launch", "managed-codex"}
	want = append(slices.Clone(wrapper), "--sandbox", "read-only", "--ask-for-approval", "never")
	got, err = n.codexReadonlyArgs("managed-codex", wrapper, "plan")
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("safe managed arguments were refused: %q (%v)", got, err)
	}
}

func TestReadOnlyRuntimeStartRefusesUnverifiedRuntimes(t *testing.T) {
	for _, agent := range []string{"dsh", "pi", "agy", "claude"} {
		t.Run(agent, func(t *testing.T) {
			n, _ := runtimeNode(t)
			hello := dshHello()
			hello["launchers"] = []map[string]any{{"name": "sample", "agent": agent}}
			host := dialRuntime(t, n, hello)
			_, err := nodeCall(t, n, "session.start", map[string]any{
				"cwd": "/w/app", "launcher": "sample", "permission_mode": "plan", "prompt": "Inspect the project",
			})
			if rpcCode(err) != "readonly_unsupported" || len(host.got("session.start")) != 0 {
				t.Fatalf("start: %v, requests %v", err, host.got("session.start"))
			}
		})
	}
}

// A runtime that promises read-only starts (caps.readonly) gets them: the plan mode reaches it as is; whether it can
// honor them is its to refuse (#3238).
func TestReadOnlyRuntimeStartReachesReadonlyRuntime(t *testing.T) {
	n, _ := runtimeNode(t)
	hello := paseoEngineHello()
	hello["caps"].(map[string]any)["readonly"] = true
	host := dialRuntime(t, n, hello)
	host.answer = func(method string, params json.RawMessage) (any, error) {
		return map[string]any{"session": map[string]any{"session_id": "paseo-readonly", "status": "idle", "cwd": "/w/app"}}, nil
	}
	for _, launcher := range []string{"paseo-claude", "paseo-codex"} {
		if _, err := nodeCall(t, n, "session.start", map[string]any{
			"cwd": "/w/app", "launcher": launcher, "permission_mode": "plan", "prompt": "Inspect the project",
		}); err != nil {
			t.Fatalf("%q: %v", launcher, err)
		}
	}
	got := host.got("session.start")
	if len(got) != 2 {
		t.Fatalf("starts: %v", got)
	}
	for _, raw := range got {
		var start map[string]any
		if err := json.Unmarshal(raw, &start); err != nil || start["permission_mode"] != "plan" {
			t.Fatalf("start lost the plan mode: %s (%v)", raw, err)
		}
	}
}

func TestUnattendedReadOnlyRequiresRunnerSupport(t *testing.T) {
	n, _ := runtimeNode(t)
	hello := paseoEngineHello()
	hello["caps"].(map[string]any)["readonly"] = true
	host := dialRuntime(t, n, hello)
	_, err := nodeCall(t, n, "session.start", map[string]any{"cwd": "/w/app", "launcher": "paseo-codex", "permission_mode": harnesspolicy.ModeReadOnly, "first_input_deferred": true})
	if rpcCode(err) != "readonly_unsupported" || len(host.got("session.start")) != 0 {
		t.Fatalf("interactive runner took unattended start: %v, requests %v", err, host.got("session.start"))
	}
}

func TestUnattendedStartWaitsForTheInstalledRunner(t *testing.T) {
	h := &runtimeConn{runnerStale: true}
	h.hello.Caps.UnattendedReadOnly = true
	if err := h.checkReadOnly(harnesspolicy.ModeReadOnly); rpcCode(err) != "draining" {
		t.Fatalf("stale runner accepted an unattended start: %v", err)
	}
	h.runnerStale = false
	if err := h.checkReadOnly(harnesspolicy.ModeReadOnly); err != nil {
		t.Fatalf("installed runner refused the same start: %v", err)
	}
}

func TestUnattendedReadOnlySavedSessionRequiresRunnerSupport(t *testing.T) {
	n, home := testNode(t)
	n.runtimes = newRuntimeRegistry()
	h := switchRuntimeFixture(t, n, "codex", func(method string, _ map[string]any) (any, error) {
		t.Errorf("unsupported runner received %s", method)
		return nil, nil
	})
	const id = "restricted"
	n.runtimes.setSessions(h, []proto.Session{{SessionID: id, Cwd: home, Status: proto.StatusOffline, Launcher: "codex", PermissionMode: harnesspolicy.ModeReadOnly}})
	if _, err, handled := n.runtimeResume(t.Context(), runtimeStartParams{Resume: id}); !handled || rpcCode(err) != "readonly_unsupported" {
		t.Errorf("resume without an explicit mode: %v", err)
	}
	_, err := request(t, n, "session.send", map[string]any{"session_id": id, "text": "Inspect"})
	if rpcCode(err) != "readonly_unsupported" {
		t.Errorf("automatic resume: %v", err)
	}
}

func TestUnattendedSendRejectsAStaleWorkingRunner(t *testing.T) {
	n, home := testNode(t)
	n.runtimes = newRuntimeRegistry()
	h := switchRuntimeFixture(t, n, "codex", func(method string, _ map[string]any) (any, error) {
		t.Errorf("stale runner received %s", method)
		return nil, nil
	})
	h.hello.Caps.UnattendedReadOnly = true
	const id = "reading"
	n.runtimes.setSessions(h, []proto.Session{{SessionID: id, Cwd: home, Status: proto.StatusWorking, PermissionMode: harnesspolicy.ModeReadOnly}})
	// The Manager selected this session before the replacement was installed.
	h.runnerStale = true
	_, err := request(t, n, "session.send", map[string]any{"session_id": id, "text": "Next assignment", "once_id": "assignment"})
	if code, data := refusalOf(t, err); code != "draining" || data["delivered"] != deliveredNone {
		t.Fatalf("expected refusal before delivery, got %v", err)
	}
}
