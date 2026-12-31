package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/node/sessiondigest"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

type sendAppServer struct{ *fakeAppServer }

func (app sendAppServer) Spawn(context.Context, codex.Launch) (io.ReadWriteCloser, error) {
	client, server := net.Pipe()
	app.out = server
	go app.serve(server)
	return client, nil
}

func TestAgentSendResumesTheRuntimeWithItsTurnSettings(t *testing.T) {
	for _, tc := range []struct{ name, model, effort, wantModel, wantEffort string }{
		{"both", "next-model", "xhigh", "next-model", "xhigh"},
		{"model", "next-model", "", "next-model", "low"},
		{"effort", "", "xhigh", "original-model", "xhigh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n, home := testNode(t)
				host := NewRuntimeHost("fixture", filepath.Join(home, "runtime.sock"))
				n.runtimes = host.reg
				app := sendAppServer{&fakeAppServer{t: t, ended: make(chan struct{}), results: map[string]any{
					"thread/resume": map[string]any{"thread": map[string]string{"id": "original-thread"}},
					"turn/start":    map[string]any{"turn": map[string]string{"id": "follow-up"}},
				}}}
				driver := codex.NewRuntime(codex.Config{Spawner: app, PersonaExecutable: "personad",
					TicketIssuer: companionTicket(func(context.Context, string) (string, error) { return "fixture", nil })})
				const id = "resting-session"
				record, _ := json.Marshal(map[string]string{"session_id": id, "thread": "original-thread", "cwd": home,
					"launcher": "codex", "model": "original-model", "effort": "low"})
				if err := driver.AdoptOffline([]harness.OfflineTransfer{{SessionID: id, Record: record}}); err != nil {
					t.Fatal(err)
				}
				host.serveCompanion(t.Context(), "codex", driver.Serve)
				synctest.Wait()
				if _, err := request(t, n, "session.modes", map[string]any{"session_id": id, "model": "next-model"}); rpcCode(err) != proto.CodeModesUnsupported {
					t.Fatalf("offline session.modes = %v", err)
				}
				send := map[string]any{"session_id": id, "client_msg_id": "repeatable", "text": "Continue",
					"agent_send_settings": true, "model": tc.model, "effort": tc.effort}
				for range 2 {
					if _, err := request(t, n, "session.send", send); err != nil {
						t.Fatal(err)
					}
				}
				resume, turns := app.sent("thread/resume"), app.sent("turn/start")
				if len(resume) != 1 || len(turns) != 1 || len(app.sent("turn/steer")) != 0 {
					t.Fatalf("resume = %v, turns = %v", resume, turns)
				}
				var thread struct {
					ThreadID, Model string
					Config          struct {
						Effort string `json:"model_reasoning_effort"`
					}
				}
				if err := json.Unmarshal(resume[0].Params, &thread); err != nil || thread.ThreadID != "original-thread" ||
					thread.Model != tc.wantModel || thread.Config.Effort != tc.wantEffort {
					t.Fatalf("thread/resume = %s", resume[0].Params)
				}
				var turn struct {
					ThreadID, Model, Effort, ClientUserMessageID string
					Input                                        []struct{ Text string }
				}
				if err := json.Unmarshal(turns[0].Params, &turn); err != nil || turn.ThreadID != "original-thread" ||
					turn.ClientUserMessageID != "repeatable" || len(turn.Input) != 1 || turn.Input[0].Text != "Continue" ||
					turn.Model != tc.wantModel || turn.Effort != tc.wantEffort {
					t.Fatalf("turn/start = %s", turns[0].Params)
				}
			})
		})
	}
}

func TestRuntimeHostReplaysAnOfflineBatchThroughTheDriverRPC(t *testing.T) {
	t.Parallel()
	path := t.TempDir()
	rh := NewRuntimeHost("fixture", filepath.Join(path, "runtime.sock"))
	rh.logger = log.New(io.Discard, "", 0)
	connect := func(driver *codex.Runtime, stamp int64, stale bool) (*runtimeConn, <-chan struct{}) {
		left, right := net.Pipe()
		t.Cleanup(func() { _ = left.Close(); _ = right.Close() })
		host := rpc.New("host", left)
		h := rh.reg.add(host)
		h.runner = &noderunner.Record{Kind: "codex", At: time.Unix(stamp, 0)}
		h.runnerStale = stale
		listed := make(chan struct{})
		host.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
			if method != "runtime.hello" {
				return nil, fmt.Errorf("unexpected driver call %q", method)
			}
			var hello runtimeHello
			if err := json.Unmarshal(raw, &hello); err != nil {
				return nil, err
			}
			_, err := rh.reg.hello(h, hello, nil)
			return nil, err
		}
		host.OnEvent = func(event string, raw json.RawMessage) {
			if event != "runtime.sessions" {
				return
			}
			rh.event(h, event, raw)
			select {
			case <-listed:
			default:
				close(listed)
			}
		}
		go func() { _ = host.Serve(t.Context(), left) }()
		go func() { _ = driver.Serve(t.Context(), right) }()
		return h, listed
	}
	state := filepath.Join(path, "successor.json")
	old, next := codex.NewRuntime(codex.Config{}), codex.NewRuntime(codex.Config{State: state})
	var entries []harness.OfflineTransfer
	for i := range 1000 {
		id := fmt.Sprintf("history-%04d", i)
		record, _ := json.Marshal(map[string]string{"session_id": id, "thread": "thread-" + id})
		entries = append(entries, harness.OfflineTransfer{SessionID: id, Record: record})
	}
	if err := old.AdoptOffline(entries); err != nil {
		t.Fatal(err)
	}
	from, sourceReady := connect(old, 1, true)
	to, targetReady := connect(next, 2, false)
	for _, ready := range []<-chan struct{}{sourceReady, targetReady} {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("driver did not publish its initial inventory")
		}
	}
	start := time.Now()
	rh.coordinator().Pass(t.Context(), []runnergen.Runner{genRunner{from, rh.reg}, genRunner{to, rh.reg}})
	elapsed := time.Since(start)
	for _, entry := range entries {
		if rh.reg.ownerOf(entry.SessionID) != to || rh.coordinator().Moves.Epoch(entry.SessionID) != 1 {
			t.Fatalf("owner or epoch missing for %s", entry.SessionID)
		}
	}
	if held, draining := old.Held(); held != 0 || !draining {
		t.Fatalf("source held=%d draining=%v", held, draining)
	}
	raw, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	var saved []struct {
		Session string `json:"session_id"`
		Thread  string `json:"thread"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved) != len(entries) {
		t.Fatalf("successor saved %d/%d records: %v", len(saved), len(entries), err)
	}
	for i, s := range saved {
		if s.Session != entries[i].SessionID || s.Thread != "thread-"+s.Session {
			t.Fatalf("native thread lost for %s", entries[i].SessionID)
		}
	}
	t.Logf("1,000 offline sessions crossed host, RPC and Codex storage in %s", elapsed)
}

func TestOfflineBatchUpdatesBothSessionLookups(t *testing.T) {
	reg := newRuntimeRegistry()
	from, to := reg.add(nil), reg.add(nil)
	reg.setSessions(from, []proto.Session{
		{SessionID: "history", Status: proto.StatusIdle},
		{SessionID: "active", Status: proto.StatusIdle},
		{SessionID: "already", Status: proto.StatusOffline},
	})
	reg.setSessions(to, []proto.Session{{SessionID: "already", Status: proto.StatusWorking, Title: "Current"}})

	reg.movedOffline([]string{"history", "already"}, from, to)

	if _, ok := from.row("history"); ok {
		t.Fatal("the predecessor still claims the transferred session")
	}
	if row, ok := from.row("active"); !ok || row.SessionID != "active" {
		t.Fatal("the predecessor lost its remaining live session")
	}
	if row, owner, ok := reg.rowOf("history"); !ok || owner != to || row.SessionID != "history" {
		t.Fatal("the successor cannot answer for the transferred session")
	}
	if row, ok := to.row("already"); !ok || row.Status != proto.StatusWorking || row.Title != "Current" {
		t.Fatal("the transfer replaced a live row already published by the successor")
	}
}

func TestClaudeCompanionUsesConfiguredLaunchers(t *testing.T) {
	n, _ := testNode(t)
	host := &RuntimeHost{node: n, path: n.runtimePath()}
	defaultCLI := filepath.Join(t.TempDir(), "claude")
	launcherCache.Lock()
	previous, previousCLI, previousHome := launcherCache.list, launcherCache.native, launcherCache.nativeHome
	launcherCache.nativeHome = userHome()
	launcherCache.list = []proto.Launcher{
		{Name: "claude-custom", Source: "path"},
		{Name: "claude-shell", Source: "zshrc"},
		{Name: "codex-custom", Agent: "codex"},
	}
	launcherCache.native = map[string]string{"claude": defaultCLI}
	launcherCache.Unlock()
	t.Cleanup(func() {
		launcherCache.Lock()
		launcherCache.list, launcherCache.native, launcherCache.nativeHome = previous, previousCLI, previousHome
		launcherCache.Unlock()
	})
	n.setManaged([]proto.ManagedLauncher{{Name: "claude-managed", Model: "configured-model"}})

	specs := map[string]claude.LauncherSpec{}
	for _, spec := range host.launchersOf("claude", "", "") {
		specs[spec.Name] = spec
	}
	managed := specs["claude-managed"]
	if managed.Model != "configured-model" {
		t.Fatalf("managed launcher = %+v", managed)
	}
	// A headless Agent's report and review run without a card, as on a terminal start.
	for name, spec := range specs {
		i := slices.Index(spec.Args, "--allowedTools")
		if i < 0 || i+1 >= len(spec.Args) || !strings.HasPrefix(spec.Args[i+1], n.agentAllowedTools(false)) ||
			!strings.Contains(spec.Args[i+1], "mcp__persona__report_to_supervisor") || !strings.Contains(spec.Args[i+1], "mcp__persona__task_review") {
			t.Fatalf("%s: allowed tools in %v", name, spec.Args)
		}
	}
	if shell := loginShellProgram(); shell != "" {
		for _, name := range []string{"claude", "claude-custom", "claude-shell", "claude-managed"} {
			spec := specs[name]
			if spec.Binary != shell || len(spec.Args) < 4 || spec.Args[0] != "-ic" || spec.Args[2] != "persona" {
				t.Fatalf("%s launcher = %+v", name, spec)
			}
		}
		if script := specs["claude"].Args[1]; strings.Contains(script, `builtin eval -- 'claude "$@"'`) || !strings.Contains(script, "exec "+scriptPath(defaultCLI)) {
			t.Fatalf("default launcher script = %q", script)
		}
		if want := "exec " + scriptPath(n.bin) + " launch " + scriptPath("claude-managed") + ` "$@"`; managed.Args[1] != want {
			t.Fatalf("managed script = %q, want %q", managed.Args[1], want)
		}
	} else if managed.Binary != n.bin || len(managed.Args) < 2 || !slices.Equal(managed.Args[:2], []string{"launch", "claude-managed"}) {
		t.Fatalf("managed launcher without Git Bash = %+v", managed)
	}
	if specs["codex-custom"].Name != "" {
		t.Fatal("a launcher assigned to Codex was offered by Claude")
	}
}

func TestManagedAppServerCompanionsUseTheInteractiveLauncher(t *testing.T) {
	n, _ := testNode(t)
	host := &RuntimeHost{node: n, path: n.runtimePath()}
	n.setManaged([]proto.ManagedLauncher{
		{Name: "codex-provider", Agent: "codex", Model: "configured-model"},
	})
	for dialect, name := range map[string]string{"codex": "codex-provider"} {
		spec, ok := host.appServerProfile(dialect, name)
		if !ok || spec.Model != "configured-model" {
			t.Fatalf("%s profile = %+v, found %v", dialect, spec, ok)
		}
		if shell := loginShellProgram(); shell != "" {
			want := "exec " + scriptPath(n.bin) + " launch " + scriptPath(name) + ` "$@"`
			if spec.Shell != shell || spec.Command != want || len(spec.Args) != 0 {
				t.Fatalf("%s profile = %+v, want %q in %q", dialect, spec, want, shell)
			}
		} else if spec.Shell != "" || spec.Command != n.bin || !slices.Equal(spec.Args, []string{"launch", name}) {
			t.Fatalf("%s profile without Git Bash = %+v", dialect, spec)
		}
	}
}

// sharedHost is a resident node's runtime host on a short temp socket, listening until the test ends.
func sharedHost(t *testing.T) *RuntimeHost {
	t.Helper()
	dir := testhome.ShortDir(t)
	rh := NewRuntimeHost("test", filepath.Join(dir, "runtime.sock"))
	rh.logger = log.New(io.Discard, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := rh.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	return rh
}

func (f *fakeRuntime) hubStates() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.hubs)
}

// A resident node's runtimes connect before any hub does and stay connected while the hub reconnects: the next
// connection lists their sessions in its first list, and drives them, with no reconnect on the runtime's side. They
// hear the hub come and go.
func TestRuntimeStaysAcrossHubConnections(t *testing.T) {
	rh := sharedHost(t)
	rt := dialRuntimeAt(t, rh.path, dshHello()) // no hub yet
	if hub, _ := rt.helloR["hub"].(bool); hub {
		t.Fatal("hello said a hub is connected before one was")
	}
	if f, _ := json.Marshal(rt.helloR["features"]); string(f) != `["prefer_running","handover","transcript","launchers","start_params","modes","codex_thread","unlisted_transcripts","usage","usage_windows","leader_tools","session_mcp"]` {
		t.Fatalf("features %s", f)
	}
	_ = rt.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-1", "status": "done"}}})
	waitFor(t, "the list kept without a hub", func() bool { return len(rh.reg.appendSessions(nil)) == 1 })

	a, _ := runtimeNodeOn(t, rh)
	if _, ok := listed(t, a)["session-1"]; !ok {
		t.Fatal("the first hub connection does not list what the runtime said before it")
	}
	waitFor(t, "told a hub is here", func() bool { return slices.Equal(rt.hubStates(), []bool{true}) })
	if _, err := nodeCall(t, a, "session.watch", map[string]any{"session_id": "session-1", "since_seq": 3}); err != nil {
		t.Fatal(err)
	}

	rh.detach(a) // that connection ends
	waitFor(t, "told the hub left", func() bool { return slices.Equal(rt.hubStates(), []bool{true, false}) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := rt.peer.Call(ctx, "interaction.create", map[string]any{"interaction": map[string]any{"kind": "permission", "session_id": "session-1"}}, nil)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != "node_gone" {
		t.Fatalf("an ask without a hub: %v (want node_gone, so the runtime asks again once one is back)", err)
	}

	b, _ := runtimeNodeOn(t, rh) // the hub reconnected
	if _, ok := listed(t, b)["session-1"]; !ok {
		t.Fatal("the next connection does not list the runtime's session")
	}
	rh.reg.mu.Lock()
	watching := len(rh.reg.watching)
	rh.reg.mu.Unlock()
	if watching != 0 {
		t.Fatal("the last connection's watches carried over (the hub watches afresh)")
	}
	if _, err := nodeCall(t, b, "session.send", map[string]any{"session_id": "session-1", "text": "back", "client_msg_id": "m-1"}); err != nil {
		t.Fatal(err)
	}
	if len(rt.got("session.send")) != 1 {
		t.Fatal("the same runtime connection does not get the next connection's send")
	}
	waitFor(t, "told a hub is here again", func() bool { return slices.Equal(rt.hubStates(), []bool{true, false, true}) })

	// A late end of the old connection (after the new one attached) changes nothing.
	rh.detach(a)
	time.Sleep(50 * time.Millisecond)
	if rh.current() != b || len(rt.hubStates()) != 3 {
		t.Fatalf("a stale detach took over: current %p, hub pushes %v", rh.current(), rt.hubStates())
	}
}

// A node serving its one connection itself (no resident node) still opens and closes its own runtime socket with it.
func TestRuntimeOwnSocketWithoutResidentNode(t *testing.T) {
	n, _ := runtimeNode(t)
	if n.runtimeHost == nil || n.runtimeHost.reg != n.runtimes || n.runtimeHost.current() != n {
		t.Fatal("no host of its own")
	}
	rt := dialRuntime(t, n, dshHello())
	if hub, _ := rt.helloR["hub"].(bool); !hub {
		t.Fatal("hello on a node serving a hub said no hub")
	}
}

// The runtime connection outlives the node's Manager connection. Only the
// built-in driver's inventory can carry a receipt through this interval.
func TestHostKeepsTerminalReceiptsWithoutAManager(t *testing.T) {
	rh, h, _ := runtimePush(t, 0)
	h.builtin = "fixture"
	row := proto.Session{SessionID: "session-1", Status: proto.StatusIdle}
	end := harness.EndTurn(&row, "native-turn", proto.LiveAnchor{Turn: 4, ClientMessageID: "input"}, time.Unix(100, 0), true)
	older := row
	older.SetTurnReceipts(&proto.TurnReceipts{})
	if sessiondigest.Key([]proto.Session{older}, 0) == sessiondigest.Key([]proto.Session{row}, 0) {
		t.Fatal("coalescing hid the boundary")
	}
	payload, err := json.Marshal(map[string]any{"sessions": []proto.Session{row}})
	if err != nil {
		t.Fatal(err)
	}
	rh.event(h, "runtime.sessions", payload)
	raw, _ := json.Marshal(end)
	rh.event(h, proto.EventTurnEnded, raw)
	got, _, ok := rh.reg.rowOf(row.SessionID)
	if !ok || got.TurnReceipts() == nil || !slices.Equal(got.TurnReceipts().Pending, []proto.TerminalTurn{end}) {
		t.Fatalf("registry dropped receipt: %+v", got.TurnReceipts())
	}
}
