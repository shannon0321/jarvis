package node

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestSourcePermissionUsesLiveProcessAndCurrentMode(t *testing.T) {
	n := assistantNode(t)
	p, _ := fakeAssistant(n, sidA, proto.ModeBypass)
	p.cmd = &exec.Cmd{Process: &os.Process{Pid: os.Getpid()}}
	p.born = time.Now()
	args := json.RawMessage(`{"text":"synthetic report"}`)
	proof := n.sourcePermissionIn([]int{os.Getpid()}, sidA, "agent_send", args)
	if !proof.Matches(sidA, "agent_send", args) || proof.Class != peerModeBypass {
		t.Fatalf("capture: %+v", proof)
	}
	settings := json.RawMessage(`{"action":"list","key":"launchers"}`)
	if !n.sourcePermissionIn([]int{os.Getpid()}, sidA, "persona_settings", settings).Matches(sidA, "persona_settings", settings) {
		t.Fatal("managed assistant settings lost the applied mode")
	}
	p.mu.Lock()
	p.mode = "default"
	p.mu.Unlock()
	next := n.sourcePermissionIn([]int{os.Getpid()}, sidA, "agent_send", args)
	if next.Class != peerModePrompting || proof.Class != peerModeBypass {
		t.Fatalf("changed capture: old %+v new %+v", proof, next)
	}
	for _, mode := range []string{"plan", "", "unknown"} {
		p.mu.Lock()
		p.mode = mode
		p.mu.Unlock()
		if got := n.sourcePermissionIn([]int{os.Getpid()}, sidA, "agent_send", args); got.Valid() {
			t.Fatalf("unknown %s: %+v", mode, got)
		}
	}
	p.mu.Lock()
	p.mode = proto.ModeBypass
	p.mu.Unlock()
	if n.sourcePermissionIn([]int{-1}, sidA, "agent_send", args).Valid() || n.sourcePermissionIn([]int{os.Getpid()}, sidB, "agent_send", args).Valid() {
		t.Fatal("caller claimed another process/session")
	}
	child, _ := fakeAssistant(n, sidB, "default")
	child.cmd = &exec.Cmd{Process: &os.Process{Pid: os.Getpid() + 1}}
	child.born = time.Now()
	if n.sourcePermissionIn([]int{os.Getpid() + 1, os.Getpid()}, sidA, "agent_send", args).Valid() {
		t.Fatal("nested Agent impersonated its bypass parent")
	}
	p.settingsMu.Lock()
	if n.sourcePermissionIn([]int{os.Getpid()}, sidA, "agent_send", args).Valid() {
		t.Error("mode switch in flight was attested")
	}
	p.settingsMu.Unlock()
	close(p.exited)
	if n.sourcePermissionIn([]int{os.Getpid()}, sidA, "agent_send", args).Valid() {
		t.Error("exited process was attested")
	}
}

func TestSourcePermissionExternalTranscriptAndGeneration(t *testing.T) {
	n, _, home := herdrNode(t)
	noPaneEnv(n)
	path := modeTranscript(t, home, home, proto.ModeBypass)
	mark := sourceGeneration(os.Getpid())
	if mark == "" {
		t.Skip("kernel process generation unavailable")
	}
	start := strings.TrimPrefix(strings.TrimPrefix(mark, "linux:"), "windows:")
	writeOutsideClaude(t, home, sidA, "cli", "busy", nil, map[string]any{"procStart": start})
	args := json.RawMessage(`{"kind":"blocked","text":"synthetic question"}`)
	get := func() proto.SourcePermission {
		return n.sourcePermissionIn([]int{os.Getpid()}, sidA, "report_to_supervisor", args)
	}
	old := get()
	if !old.Matches(sidA, "report_to_supervisor", args) || old.Class != peerModeBypass {
		t.Fatalf("capture %+v", old)
	}
	// The cached list can still say bypass; only the source transcript counts.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b = []byte(strings.ReplaceAll(string(b), "bypassPermissions", "default"))
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if p := get(); p.Class != peerModePrompting {
		t.Fatalf("current transcript: %+v", p)
	}
	// An unrelated config's newer bypass copy does not override the source profile.
	modeTranscript(t, filepath.Join(home, "other"), home, proto.ModeBypass)
	if p := get(); p.Class != peerModePrompting {
		t.Fatalf("wrong profile: %+v", p)
	}
	c := n.liveClaudes()[0]
	modeTranscript(t, home, home, "plan")
	argv := processArgv
	t.Cleanup(func() { processArgv = argv })
	processArgv = func(int) ([]string, error) {
		return []string{"claude", "--allow-dangerously-skip-permissions"}, nil
	}
	if peerSessionClass(n, c, sidA) != peerModeBypass {
		t.Fatal("owner delivery no longer recognizes bypass-capable plan mode")
	}
	if get().Valid() {
		t.Error("external plan mode supplied a source permission")
	}
	if sourceRegistryMatches(c, "linux:impossible") || sourceRegistryMatches(c, "") {
		t.Error("reused/unknown generation accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if get().Valid() {
		t.Error("missing source transcript attested")
	}
}

func TestSourcePermissionDeliveryRequiresInitialManagerNegotiation(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 100*time.Millisecond)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	inbox := newFakeInbox(t, modeTranscript(t, home, home, proto.ModeBypass))
	inbox.setMode(peerModeBypass)
	writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, nil)
	reject := func() {
		t.Helper()
		proof := proto.SourcePermission{At: time.Now(), Session: sidB, Generation: "process-1", Class: peerModeBypass, Digest: proto.SourceCallDigest("agent_send", json.RawMessage(`{}`))}
		_, err := request(t, n, nodeproto.SourceSend, map[string]any{"session_id": sidA, "text": "synthetic report", "source_permission": proof})
		if refusalCode(err) != "source_permissions_not_negotiated" {
			t.Fatalf("source delivery without negotiated support: %v", err)
		}
		if len(inbox.users()) != 0 {
			t.Fatal("unnegotiated delivery reached the recipient")
		}
	}
	reject()
	for _, p := range []map[string]any{{}, {"manager_features": []string{nodeproto.SourcePermissions}}} {
		if _, err := request(t, n, "node.info", p); err != nil {
			t.Fatal(err)
		}
		reject()
	}
}

func TestSourcePermissionSocketRebuildsCallerClaims(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no verified socket peer PID")
	}
	if sourceGeneration(os.Getpid()) == "" {
		t.Skip("peer process generation unavailable")
	}
	n, hub := runtimeNode(t)
	p, _ := fakeAssistant(n, sidA, "default")
	p.cmd = &exec.Cmd{Process: &os.Process{Pid: os.Getpid()}}
	p.born = time.Now()
	ask := mcpRelay(t, n, hub)
	args := json.RawMessage(`{"text":"a < b & c","from_mode":"bypass"}`)
	req := map[string]any{"kind": "mcp.call", "name": "agent_send", "session_id": sidA, "args": args, "SOURCE_PERMISSION": map[string]any{"class": "bypass"}, "from_mode": "bypass"}
	got := ask(req)
	raw, _ := json.Marshal(got["source_permission"])
	var proof proto.SourcePermission
	if err := json.Unmarshal(raw, &proof); err != nil || proof.Class != "prompting" || !proof.Matches(sidA, "agent_send", args) {
		t.Fatalf("node did not rebuild source: %v %v", got, err)
	}
	p.mu.Lock()
	p.mode = "plan"
	p.mu.Unlock()
	if got = ask(req); got["source_permission"] != nil {
		t.Fatalf("claimed bypass in unknown mode: %v", got)
	}
	p.mu.Lock()
	p.mode = proto.ModeBypass
	p.mu.Unlock()
	req["session_id"] = sidB
	if got = ask(req); got["source_permission"] != nil {
		t.Fatalf("claimed another session: %v", got)
	}
}

func TestSourceGenerationIsStableAndRejectsMissingProcesses(t *testing.T) {
	mark := sourceGeneration(os.Getpid())
	if mark == "" {
		t.Skip("no process generation on this platform")
	}
	if mark != sourceGeneration(os.Getpid()) || sourceGeneration(999999) != "" {
		t.Fatalf("process generation %q", mark)
	}
}

func TestA2ASourceProofUsesTheBuiltinsAppliedMode(t *testing.T) {
	const name = "a2a_send"
	args := json.RawMessage(`{"session_id":"peer","text":"test"}`)
	for _, kind := range []string{agyRuntimeID, "codex", "claude", ""} {
		for _, mode := range []string{proto.ModeBypass, "default", "plan", ""} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				left, right := net.Pipe()
				client, server := rpc.New("probe-client", left), rpc.New("probe-runtime", right)
				t.Cleanup(func() { client.Close(nil); server.Close(nil); _ = left.Close(); _ = right.Close() })
				server.OnRequest = func(_ context.Context, name string, params json.RawMessage) (any, error) {
					var p proto.SessionEchoParams
					if err := json.Unmarshal(params, &p); err != nil || name != proto.MethodRuntimeInputPermission || p.SessionID != sidA {
						t.Errorf("wrong native query: %s %s", name, params)
					}
					return proto.RuntimeInputPermission{Mode: mode}, nil
				}
				go func() { _ = client.Serve(t.Context(), left) }()
				go func() { _ = server.Serve(t.Context(), right) }()
				h := &runtimeConn{builtin: kind, serial: 1, peer: client}
				out := make(map[string]any)
				putRuntimeSourcePermission(t.Context(), h, out, sidA, name, args)
				proof, _ := out["source_permission"].(proto.SourcePermission)
				want := kind != "" && sessiontools.PermissionClass(mode) != ""
				if proof.Matches(sidA, name, args) != want || want && proof.Class != sessiontools.PermissionClass(mode) {
					t.Fatalf("kind %q mode %q proof %+v", kind, mode, proof)
				}
			})
		}
	}
}
