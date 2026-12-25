package node

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The thinking effort of a Codex thread the phone drives through its app-server (codex_effort.go), against the
// synthetic app-server of codex_remote_test.go.

func paneRow(t *testing.T, n *Node, id string) proto.Session {
	t.Helper()
	for _, s := range n.sessionList(context.Background(), false) {
		if s.SessionID == id {
			return s
		}
	}
	t.Fatalf("no row for %s", id)
	return proto.Session{}
}

// effortPane is daemonPane on a node that keeps the phone's choices (as New's does).
func effortPane(t *testing.T) (*Node, *remoteFixture, *codexRemote) {
	t.Helper()
	n, f, c, _ := daemonPane(t)
	n.modes = map[string]sessionModes{}
	return n, f, c
}

func joinPane(t *testing.T, n *Node) {
	t.Helper()
	attachCodexFixturePanes(t, n)
	waitFor(t, "joined", func() bool { route, _ := n.codexRoute(remoteRaw); return route == codexRouteAppServer })
}

func threadOf(c *codexRemote, id string) remoteThread {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.threads[id]
}

// pendingOf is the choice kept for a session's next turn/start, as stored ("" none; not checked against a connection).
func pendingOf(n *Node, id string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if p := n.modes[id].Codex; p != nil {
		return p.Effort
	}
	return ""
}

// endTurn finishes the pane's running turn, so the phone's next message is a turn/start again.
func endTurn(t *testing.T, f *remoteFixture, c *codexRemote) {
	t.Helper()
	turn := threadOf(c, remoteRaw).turn
	f.push(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": remoteRaw, "turn": map[string]any{"id": turn}}})
	waitFor(t, "the turn ends", func() bool { return threadOf(c, remoteRaw).turn == "" })
}

func TestCodexSendUsesTheRequestedSettingsOnTheSameThread(t *testing.T) {
	n, f, _ := effortPane(t)
	if route, _ := n.codexRoute(remoteRaw); route != codexRouteTerminal {
		t.Fatalf("unexpected route before the send: %s", route)
	}
	_, err := request(t, n, "session.send", map[string]any{
		"session_id": remoteRaw, "text": "Check the sample.", "agent_send_settings": true,
		"model": "example-sol", "effort": "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if joined := f.sent("thread/resume"); len(joined) != 1 || joined[0]["threadId"] != remoteRaw {
		t.Fatalf("the send did not join the original writer: %v", joined)
	}
	starts := f.sent("turn/start")
	if len(starts) != 1 || starts[0]["threadId"] != remoteRaw || starts[0]["model"] != "example-sol" || starts[0]["effort"] != "high" {
		t.Fatalf("turn/start: %v", starts)
	}
	if s := paneRow(t, n, remoteRaw); s.Model != "example-sol" || s.Effort != "high" {
		t.Fatalf("row: model=%s effort=%s", s.Model, s.Effort)
	}
}

func TestCodexTerminalPickerAppliesOnTheNextExplicitSend(t *testing.T) {
	n, f, _ := effortPane(t)
	writeRollout(t, n.home, remoteRaw, n.home, time.Now(), time.Now())
	n.state.Put(remoteRaw, sessions.Record{Launcher: "codex", Cwd: n.home, Model: "example-old"})
	reply, err := request(t, n, "session.modes", map[string]any{"session_id": remoteRaw, "model": "example-sol", "effort": "high"})
	if err != nil || reply["pending_switch"] == nil {
		t.Fatalf("queue model: %v, %v", reply, err)
	}
	if f.count("thread/settings/update") != 0 || f.count("turn/start") != 0 {
		t.Fatal("the picker itself sent settings or started a turn")
	}
	_, err = request(t, n, "session.send", map[string]any{"session_id": remoteRaw, "text": "Check the sample.", "apply_switch": true})
	starts := f.sent("turn/start")
	if err != nil || len(starts) != 1 || starts[0]["threadId"] != remoteRaw || starts[0]["model"] != "example-sol" || starts[0]["effort"] != "high" {
		t.Fatalf("send used different settings: %v, %v", starts, err)
	}
	if n.pendingSwitch(remoteRaw) != nil {
		t.Fatal("the successful send did not consume the queued choice")
	}
}

func TestCodexSendQueuesSettingsInOrderBehindTheRunningTurn(t *testing.T) {
	n, f, c := effortPane(t)
	joinPane(t, n)
	turnEvent := func(method, id string) {
		t.Helper()
		f.mu.Lock()
		f.active = method == "turn/started"
		f.mu.Unlock()
		params, err := json.Marshal(map[string]any{"threadId": remoteRaw, "turn": map[string]any{"id": id}})
		if err != nil {
			t.Fatal(err)
		}
		c.message(codexMessage{Method: method, Params: params})
	}
	// The fixture's periodic thread/read must agree with its native turn events.
	f.mu.Lock()
	f.response = func(method string, _ map[string]any) (any, bool) {
		if method != "turn/start" {
			return nil, false
		}
		f.mu.Lock()
		f.active = true
		f.mu.Unlock()
		return map[string]any{"turn": map[string]any{"id": fmt.Sprintf("turn-%d", f.count("turn/start"))}}, true
	}
	f.mu.Unlock()
	turnEvent("turn/started", "already-running")
	if got := threadOf(c, remoteRaw).turn; got != "already-running" {
		t.Fatalf("existing turn = %q, want already-running", got)
	}
	picks := []struct{ text, model, effort string }{
		{"First request", "example-sol", "xhigh"},
		{"Second request", "example-model", "medium"},
	}
	for _, pick := range picks {
		reply, err := request(t, n, "session.send", map[string]any{"session_id": remoteRaw, "text": pick.text,
			"agent_send_settings": true, "model": pick.model, "effort": pick.effort})
		if err != nil || reply["queued"] != true {
			t.Fatalf("enqueue: %v, %v", reply, err)
		}
	}
	if f.count("turn/start") != 0 || f.count("turn/steer") != 0 {
		t.Fatal("settings reached the running turn")
	}
	previous := "already-running"
	for i, pick := range picks {
		turnEvent("turn/completed", previous)
		next := fmt.Sprintf("turn-%d", i+1)
		waitFor(t, next+" starts after "+previous, func() bool { return threadOf(c, remoteRaw).turn == next })
		starts := f.sent("turn/start")
		if len(starts) != i+1 {
			t.Fatalf("started %d queued turns, want %d", len(starts), i+1)
		}
		previous = next
		got := starts[i]
		if got["threadId"] != remoteRaw || got["model"] != pick.model || got["effort"] != pick.effort || inputText(got) != pick.text {
			t.Fatalf("turn %d: %v", i+1, got)
		}
	}
	turnEvent("turn/completed", previous)
	if f.count("turn/steer") != 0 {
		t.Fatal("queued settings steered a turn")
	}
}

// A herdr pane: on the terminal route it is refused as before; joined on its app-server only its effort changes, through
// thread/settings/update, among Codex's levels (model/list names no model here), and the row says so.
func TestCodexEffortOnAJoinedPane(t *testing.T) {
	n, f, c := effortPane(t)
	ctx := context.Background()
	writeRollout(t, n.home, remoteRaw, n.home, time.Now(), time.Now())
	if s := paneRow(t, n, remoteRaw); len(s.Efforts) != 0 || s.Effort != "" {
		t.Fatalf("a pane on the terminal route offers efforts: %v %q", s.Efforts, s.Effort)
	}
	if err := n.setModes(ctx, remoteRaw, "", "high"); err == nil || !strings.Contains(err.Error(), "Codex 的会话不支持") {
		t.Fatalf("terminal route: %v", err)
	}
	joinPane(t, n)
	s := paneRow(t, n, remoteRaw)
	if !slices.Equal(s.Efforts, proto.CodexEffortLevels) || s.PermissionMode != "" {
		t.Fatalf("joined: efforts %v mode %q", s.Efforts, s.PermissionMode)
	}
	if err := n.setModes(ctx, remoteRaw, "plan", ""); err == nil || !strings.Contains(err.Error(), "只能改思考强度") {
		t.Fatalf("a permission mode: %v", err)
	}
	if err := n.setModes(ctx, remoteRaw, "plan", "high"); err == nil {
		t.Fatal("a permission mode with an effort went through")
	}
	if err := n.setModes(ctx, remoteRaw, "", "turbo"); err == nil || !strings.Contains(err.Error(), "minimal / low") {
		t.Fatalf("an unknown level: %v", err)
	}
	if f.count("thread/settings/update") != 0 {
		t.Fatal("refused changes reached the app-server")
	}
	if err := n.setModes(ctx, remoteRaw, "", "ultra"); err != nil { // Codex's level, not one of Claude's
		t.Fatal(err)
	}
	up := f.sent("thread/settings/update")
	if len(up) != 1 || up[0]["threadId"] != remoteRaw || up[0]["effort"] != "ultra" || len(up[0]) != 2 {
		t.Fatalf("thread/settings/update %v", up)
	}
	if s := paneRow(t, n, remoteRaw); s.Effort != "ultra" {
		t.Fatalf("row effort %q", s.Effort)
	}
	// The app-server reads it back on its own refresh.
	if err := c.refresh(); err != nil || threadOf(c, remoteRaw).effort != "ultra" {
		t.Fatalf("refresh: %v %q", err, threadOf(c, remoteRaw).effort)
	}
	// Taken at once: the phone's next turn does not carry it again, nor does a turn started on the computer need it.
	if err := n.send(ctx, remoteRaw, "go on", nil, sendOpts{}); err != nil {
		t.Fatal(err)
	}
	if starts := f.sent("turn/start"); len(starts) != 1 || starts[0]["effort"] != nil {
		t.Fatalf("turn/start %v", starts)
	}
	if info, err := n.sessionInfo(ctx, remoteRaw); err != nil || info["effort"] != "ultra" {
		t.Fatalf("session.info %v %v", info["effort"], err)
	}
}

// An app-server without thread/settings/update (-32601): the choice waits for the phone's next turn/start (a steer
// takes none), is shown as the effort meanwhile, and goes once.
func TestCodexEffortPendingGoesWithTheNextTurn(t *testing.T) {
	n, f, c := effortPane(t)
	ctx := context.Background()
	joinPane(t, n)
	f.mu.Lock()
	f.reject, f.rejectCode = "thread/settings/update", -32601
	f.mu.Unlock()
	f.push(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": remoteRaw, "turn": map[string]any{"id": "turn-0"}}})
	waitFor(t, "a turn runs", func() bool { return threadOf(c, remoteRaw).turn == "turn-0" })
	if err := n.setModes(ctx, remoteRaw, "", "low"); err != nil {
		t.Fatal(err)
	}
	if f.count("thread/settings/update") != 1 || pendingOf(n, remoteRaw) != "low" {
		t.Fatalf("not pending: %d %q", f.count("thread/settings/update"), pendingOf(n, remoteRaw))
	}
	if s := paneRow(t, n, remoteRaw); s.Effort != "low" {
		t.Fatalf("row effort %q", s.Effort)
	}
	if err := n.send(ctx, remoteRaw, "while it works", nil, sendOpts{}); err != nil {
		t.Fatal(err)
	}
	if steers := f.sent("turn/steer"); len(steers) != 1 || steers[0]["effort"] != nil || pendingOf(n, remoteRaw) != "low" {
		t.Fatalf("turn/steer %v, pending %q", steers, pendingOf(n, remoteRaw))
	}
	f.push(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": remoteRaw, "turn": map[string]any{"id": "turn-0"}}})
	waitFor(t, "the turn ends", func() bool { return threadOf(c, remoteRaw).turn == "" })
	if err := n.send(ctx, remoteRaw, "next", nil, sendOpts{}); err != nil {
		t.Fatal(err)
	}
	if starts := f.sent("turn/start"); len(starts) != 1 || starts[0]["effort"] != "low" {
		t.Fatalf("turn/start %v", starts)
	}
	if pendingOf(n, remoteRaw) != "" || threadOf(c, remoteRaw).effort != "low" {
		t.Fatalf("still pending %q, thread %q", pendingOf(n, remoteRaw), threadOf(c, remoteRaw).effort)
	}
	f.push(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": remoteRaw, "turn": map[string]any{"id": "turn-1"}}})
	waitFor(t, "the turn ends", func() bool { return threadOf(c, remoteRaw).turn == "" })
	if err := n.send(ctx, remoteRaw, "after", nil, sendOpts{}); err != nil {
		t.Fatal(err)
	}
	if starts := f.sent("turn/start"); len(starts) != 2 || starts[1]["effort"] != nil {
		t.Fatalf("turn/start %v", starts)
	}
	if s := paneRow(t, n, remoteRaw); s.Effort != "low" {
		t.Fatalf("row effort %q", s.Effort)
	}
}

// A kept choice holds for the connection and thread it was made on: not after its app-server unloads the thread (the
// session ended there), not on a new connection (a reconnect, maybe to an app-server that takes the setting).
func TestCodexEffortPendingStaysWithItsConnection(t *testing.T) {
	n := remoteTestNode(t)
	n.modes = map[string]sessionModes{}
	home := t.TempDir()
	f, c := connectRemoteFixture(t, n, home, "one", remoteRaw)
	id := n.registerCodex(home, remoteRaw, "")
	ctx := context.Background()
	f.mu.Lock()
	f.reject, f.rejectCode = "thread/settings/update", -32601
	f.mu.Unlock()
	if err := n.setModes(ctx, id, "", "low"); err != nil || pendingOf(n, id) != "low" {
		t.Fatalf("not pending: %v %q", err, pendingOf(n, id))
	}
	f.mu.Lock()
	f.threads = nil
	f.mu.Unlock()
	if err := c.refresh(); err != nil || pendingOf(n, id) != "" {
		t.Fatalf("unloaded: %v, pending %q", err, pendingOf(n, id))
	}
	f.mu.Lock()
	f.threads = []string{remoteRaw}
	f.mu.Unlock()
	if err := c.refresh(); err != nil {
		t.Fatal(err)
	}
	if err := n.setModes(ctx, id, "", "low"); err != nil || pendingOf(n, id) != "low" {
		t.Fatalf("not pending again: %v %q", err, pendingOf(n, id))
	}
	// Asked for another thread of the same connection: nothing, and the stale choice goes.
	if _, e := n.codexPendingTurn(id, c, remoteThread{id: remoteOther}); e != "" || pendingOf(n, id) != "" {
		t.Fatalf("another thread: %q, pending %q", e, pendingOf(n, id))
	}
	if err := n.setModes(ctx, id, "", "low"); err != nil || pendingOf(n, id) != "low" {
		t.Fatalf("not pending a third time: %v %q", err, pendingOf(n, id))
	}
	c.close()
	f2, _ := connectRemoteFixture(t, n, home, "one", remoteRaw)
	var row proto.Session
	for _, s := range n.codexSessions(map[string]bool{}) {
		if s.SessionID == id {
			row = s
		}
	}
	if row.SessionID == "" || len(row.Efforts) == 0 || row.Effort != "" || pendingOf(n, id) != "" {
		t.Fatalf("after the reconnect: row %v %q, pending %q", row.Efforts, row.Effort, pendingOf(n, id))
	}
	if err := n.sendCodex(ctx, id, "next", nil); err != nil {
		t.Fatal(err)
	}
	if starts := f2.sent("turn/start"); len(starts) != 1 || starts[0]["effort"] != nil {
		t.Fatalf("turn/start on the new connection %v", starts)
	}
}

// The levels are the thread's model's (model/list), checked on the way in, and the effort is what the app-server says
// the thread is configured with. A session an app-server lists (not a pane) goes the same way, through the node's
// external branch; a level Codex itself refuses is said and not kept; a model without any offers and takes none.
func TestCodexEffortFollowsTheModel(t *testing.T) {
	n := remoteTestNode(t)
	n.modes = map[string]sessionModes{}
	home := t.TempDir()
	f, c := connectRemoteFixture(t, n, home, "one", remoteRaw)
	f.mu.Lock()
	f.models = map[string]any{"data": []any{
		map[string]any{"id": "gpt-test", "model": "gpt-test", "defaultReasoningEffort": "low", "supportedReasoningEfforts": []any{
			map[string]any{"reasoningEffort": "low", "description": "快"}, map[string]any{"reasoningEffort": "high", "description": "慢"}}},
		map[string]any{"id": "plain", "model": "plain", "supportedReasoningEfforts": []any{}},
	}}
	f.threadModel = "gpt-test"
	f.mu.Unlock()
	c.loadModels()
	if err := c.refresh(); err != nil {
		t.Fatal(err)
	}
	if lists := f.sent("model/list"); len(lists) == 0 || lists[len(lists)-1]["includeHidden"] != true {
		t.Fatalf("model/list %v", lists)
	}
	id := n.registerCodex(home, remoteRaw, "")
	row := func() proto.Session {
		t.Helper()
		for _, s := range n.codexSessions(map[string]bool{}) {
			if s.SessionID == id {
				return s
			}
		}
		t.Fatal("no row")
		return proto.Session{}
	}
	// A thread that sets no effort (reasoningEffort null) runs with its model's default.
	if s := row(); s.Effort != "low" {
		t.Fatalf("unset effort shows %q", s.Effort)
	}
	f.mu.Lock()
	f.threadEffort = "high"
	f.mu.Unlock()
	if err := c.refresh(); err != nil {
		t.Fatal(err)
	}
	if s := row(); s.SourceKind != "codex_app_server" || !slices.Equal(s.Efforts, []string{"low", "high"}) || s.Effort != "high" {
		t.Fatalf("row %s %v %q", s.SourceKind, s.Efforts, s.Effort)
	}
	modes := func(effort string) error {
		_, err := request(t, n, "session.modes", map[string]any{"session_id": id, "effort": effort})
		return err
	}
	if err := modes("xhigh"); err == nil || !strings.Contains(err.Error(), "low / high") {
		t.Fatalf("a level the model does not take: %v", err)
	}
	if err := modes("low"); err != nil {
		t.Fatal(err)
	}
	if up := f.sent("thread/settings/update"); len(up) != 1 || up[0]["effort"] != "low" {
		t.Fatalf("thread/settings/update %v", up)
	}
	if s := row(); s.Effort != "low" {
		t.Fatalf("row effort %q", s.Effort)
	}
	f.mu.Lock()
	f.reject, f.rejectCode = "thread/settings/update", -32602
	f.mu.Unlock()
	if err := modes("high"); refusalCode(err) != "codex_refused" || pendingOf(n, id) != "" {
		t.Fatalf("refused by Codex: %v, pending %q", err, pendingOf(n, id))
	}
	f.mu.Lock()
	f.reject, f.threadModel = "", "plain"
	f.mu.Unlock()
	if err := c.refresh(); err != nil {
		t.Fatal(err)
	}
	if s := row(); len(s.Efforts) != 0 || s.Effort != "" {
		t.Fatalf("a model without efforts: %v %q", s.Efforts, s.Effort)
	}
	if err := modes("low"); err == nil || !strings.Contains(err.Error(), "不支持设置思考强度") {
		t.Fatalf("a model without efforts took one: %v", err)
	}
	if f.count("thread/settings/update") != 2 {
		t.Fatalf("thread/settings/update calls: %d", f.count("thread/settings/update"))
	}
	// Its settings changed on the computer: thread/settings/updated says so at once.
	f.push(map[string]any{"method": "thread/settings/updated", "params": map[string]any{"threadId": remoteRaw,
		"threadSettings": map[string]any{"model": "gpt-test", "effort": "low"}}})
	waitFor(t, "the new settings", func() bool { t := threadOf(c, remoteRaw); return t.model == "gpt-test" && t.effort == "low" })
}

// Codex in a pane with no app-server (the terminal route) keeps the old refusal.
func TestCodexEffortRefusedOffTheAppServer(t *testing.T) {
	n := remoteTestNode(t)
	n.modes = map[string]sessionModes{}
	codexID := "11111111-2222-3333-4444-555555555555"
	writeRollout(t, n.home, codexID, n.home, time.Now(), time.Now())
	n.mu.Lock()
	n.agents[codexID] = host.Agent{Agent: "codex", PaneID: "w1:p1", AgentStatus: proto.StatusIdle}
	n.mu.Unlock()
	_, err := request(t, n, "session.modes", map[string]any{"session_id": codexID, "effort": "high"})
	if err == nil || !strings.Contains(err.Error(), "Codex 的会话不支持") {
		t.Errorf("%s: %v", codexID, err)
	}
	if s := paneRow(t, n, codexID); len(s.Efforts) != 0 {
		t.Errorf("%s offers efforts: %v", codexID, s.Efforts)
	}
}

func TestCodexAppServerModelSwitchAndPendingFallback(t *testing.T) {
	n, f, c := effortPane(t)
	ctx := context.Background()
	f.mu.Lock()
	f.models = map[string]any{"data": []any{
		map[string]any{"id": "acme/gpt-5-pro", "model": "acme/gpt-5-pro", "defaultReasoningEffort": "medium", "supportedReasoningEfforts": []any{
			map[string]any{"reasoningEffort": "low"}, map[string]any{"reasoningEffort": "medium"}}},
		map[string]any{"id": "beta/gpt-5-pro", "model": "beta/gpt-5-pro", "defaultReasoningEffort": "high", "supportedReasoningEfforts": []any{
			map[string]any{"reasoningEffort": "low"}, map[string]any{"reasoningEffort": "high"}, map[string]any{"reasoningEffort": "xhigh"}}},
	}}
	f.threadModel = "beta/gpt-5-pro"
	f.threadEffort = "xhigh"
	f.mu.Unlock()
	c.loadModels()
	if err := c.refresh(); err != nil {
		t.Fatal(err)
	}
	joinPane(t, n)
	s := paneRow(t, n, remoteRaw)
	if s.Capabilities.Model == nil || !*s.Capabilities.Model || s.Model != "beta/gpt-5-pro" || s.Effort != "xhigh" {
		t.Fatalf("joined row: model=%q effort=%q caps=%+v", s.Model, s.Effort, s.Capabilities)
	}

	// Switching to acme/gpt-5-pro reconciles xhigh -> medium.
	if _, err := n.setModelAndModes(ctx, remoteRaw, "acme/gpt-5-pro", "", "", false); err != nil {
		t.Fatal(err)
	}
	up := f.sent("thread/settings/update")
	if len(up) != 1 || up[0]["model"] != "acme/gpt-5-pro" || up[0]["effort"] != "medium" {
		t.Fatalf("thread/settings/update = %v", up)
	}
	if s := paneRow(t, n, remoteRaw); s.Model != "acme/gpt-5-pro" || s.Effort != "medium" {
		t.Fatalf("after switch: model=%q effort=%q", s.Model, s.Effort)
	}

	// Older app-server (-32601): sequential {model} then {effort} merges into pending and goes with next turn/start.
	f.mu.Lock()
	f.reject, f.rejectCode = "thread/settings/update", -32601
	f.mu.Unlock()
	if _, err := n.setModelAndModes(ctx, remoteRaw, "beta/gpt-5-pro", "", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := n.setModelAndModes(ctx, remoteRaw, "", "", "xhigh", false); err != nil {
		t.Fatal(err)
	}
	if s := paneRow(t, n, remoteRaw); s.Model != "beta/gpt-5-pro" || s.Effort != "xhigh" {
		t.Fatalf("pending row: model=%q effort=%q", s.Model, s.Effort)
	}
	if err := n.send(ctx, remoteRaw, "run next turn", nil, sendOpts{}); err != nil {
		t.Fatal(err)
	}
	starts := f.sent("turn/start")
	if len(starts) != 1 || starts[0]["model"] != "beta/gpt-5-pro" || starts[0]["effort"] != "xhigh" {
		t.Fatalf("turn/start = %v", starts)
	}
}

func TestCodexModelSpecPersistsOnlyItsNativeReadback(t *testing.T) {
	n, fixture, remote := effortPane(t)
	n.state.Put(remoteRaw, sessions.Record{Launcher: "codex", Model: "previous", ModelEffort: "high"})
	fixture.mu.Lock()
	fixture.threadModel, fixture.threadEffort = "same-source", "high"
	fixture.mu.Unlock()
	n.confirmCodexModel(remoteRaw, remote, remoteRaw, "same-source", "xhigh", true)
	state, _ := n.state.Get(remoteRaw)
	if got := sessionModelSpec(state); got.Revision != 0 || got.ModelID != "previous" {
		t.Fatalf("a stale native echo changed the authoritative choice: %+v", got)
	}
	fixture.mu.Lock()
	fixture.threadEffort = "xhigh"
	fixture.mu.Unlock()
	n.confirmCodexModel(remoteRaw, remote, remoteRaw, "same-source", "xhigh", true)
	state, _ = n.state.Get(remoteRaw)
	if got := sessionModelSpec(state); got.Revision != 1 || got.ModelID != "same-source" || got.Effort != "xhigh" {
		t.Fatalf("the confirmed native pair did not persist together: %+v", got)
	}
}
