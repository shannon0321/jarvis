package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestSupervisorPreparationReadsTheSessionsNativeMCPCatalog(t *testing.T) {
	t.Parallel()
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			node, app := companionOnFixture(t, ctx, dialect)
			go func() {
				app.startedThread()
				req := app.receive("mcpServerStatus/list")
				var target struct{ ThreadID, ServerName string }
				if err := json.Unmarshal(req.Params, &target); err != nil || target.ThreadID != "thread-main" || target.ServerName != "persona" {
					t.Errorf("MCP inventory target = %s, %v", req.Params, err)
				}
				app.answer(req, json.RawMessage(`{"data":[{"name":"persona","tools":{"task_review":{},"todo_get":{}}}]}`))
			}()
			var started struct{ Session proto.Session }
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": dialect + "-relay"}, &started)
			params := assistantwire.PrepareToolsRequest{SessionID: started.Session.SessionID, Role: assistantwire.ManagedRoleLeader}
			var prepared assistantwire.PrepareToolsResult
			callFixture(t, ctx, node, assistantwire.DeviceSessionPrepareTools, params, &prepared)
			if prepared.Reachable != "mcp" || prepared.Model != "fixture" {
				t.Fatalf("unexpected readiness result: %+v", prepared)
			}
		})
	}
}

// companionOnFixture serves a runtime of dialect whose one session talks to the returned app-server fixture, and
// returns the node's side of the runtime socket.
func companionOnFixture(t *testing.T, ctx context.Context, dialect string, onEvent ...func(string, json.RawMessage)) (*rpc.Peer, *appFixture) {
	t.Helper()
	return companionWithHost(t, ctx, dialect, func(context.Context, string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil }, onEvent...)
}

// companionWithHost is a companion on a fake app-server, and the node's side of its connection: handle answers its calls
// and onEvent, when given, gets its events. The peer reads both from its first frame on, so they are set before it serves.
func companionWithHost(t *testing.T, ctx context.Context, dialect string, handle func(context.Context, string, json.RawMessage) (any, error), onEvent ...func(string, json.RawMessage)) (*rpc.Peer, *appFixture) {
	t.Helper()
	native, app := newAppFixture(t)
	r := NewRuntime(Config{
		Dialect: dialect, Clock: clockFixture{}, PersonaExecutable: filepath.Join(string(filepath.Separator), "fixture", "personad"),
		Profiles: []Profile{{Name: dialect, Command: dialect}, {Name: dialect + "-relay", Command: dialect}}, TicketIssuer: ticketFixture{},
		Spawner: spawnFixture(func(context.Context, Launch) (io.ReadWriteCloser, error) { return native, nil }),
	})
	runtimeSide, nodeSide := net.Pipe()
	t.Cleanup(func() { _ = runtimeSide.Close(); _ = nodeSide.Close() })
	node := rpc.New("node", nodeSide)
	node.OnRequest = handle
	if len(onEvent) > 0 {
		node.OnEvent = onEvent[0]
	}
	go func() { _ = node.Serve(ctx, nodeSide) }()
	go func() { _ = r.Serve(ctx, runtimeSide) }()
	return node, app
}

// startedThread answers the app-server's handshake and the thread start of a new session.
func (f *appFixture) startedThread() {
	f.answer(f.receive("initialize"), map[string]any{})
	f.receive("initialized")
	req := f.receive("thread/start")
	var policy struct{ ApprovalPolicy, Sandbox string }
	if err := json.Unmarshal(req.Params, &policy); err != nil {
		f.t.Error(err)
	}
	f.answer(req, map[string]any{"thread": map[string]string{"id": "thread-main"}, "model": "fixture", "approvalPolicy": policy.ApprovalPolicy, "sandbox": policy.Sandbox})
}

// auto is the model's own default: the app-server is told no effort, since it knows no level of that name.
func TestAutoEffortIsNotNamedToTheAppServer(t *testing.T) {
	t.Parallel()
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			node, app := companionOnFixture(t, ctx, dialect)
			done := make(chan struct{})
			go func() {
				defer close(done)
				app.startedThread()
				first := app.receive("turn/start")
				if strings.Contains(string(first.Params), `"effort"`) {
					t.Errorf("turn/start params = %s", first.Params)
				}
				app.answer(first, map[string]any{"turn": map[string]string{"id": "turn-1"}})
			}()
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": dialect, "effort": "auto", "prompt": "Begin"}, nil)
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

// A message sent while the turn runs is steered into it. When the turn ended before the steer reached it, the
// app-server refuses the steer and takes nothing: the message then starts the next turn instead of being lost or
// refused.
func TestASteerThatMissesTheEndOfTheTurnStartsTheNextTurn(t *testing.T) {
	t.Parallel()
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			node, app := companionOnFixture(t, ctx, dialect)
			done := make(chan struct{})
			go func() {
				defer close(done)
				app.startedThread()
				first := app.receive("turn/start")
				app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-1"}})
				app.answer(first, map[string]any{"turn": map[string]string{"id": "turn-1"}})
				app.onThread("item/agentMessage/delta", map[string]any{"itemId": "first-reply", "turnId": "turn-1", "delta": "First reply, "})
				steer := app.receive("turn/steer")
				if !strings.Contains(string(steer.Params), `"expectedTurnId":"turn-1"`) {
					t.Errorf("steer params = %s", steer.Params)
				}
				app.onThread("item/agentMessage/delta", map[string]any{"itemId": "first-reply", "turnId": "turn-1", "delta": "with its final words."})
				app.onThread("item/completed", map[string]any{"turnId": "turn-1", "item": map[string]string{
					"type": "agentMessage", "id": "first-reply", "text": "First reply, with its final words.", "phase": "final_answer",
				}})
				app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "turn-1", "status": "completed"}})
				app.write(map[string]any{"id": steer.ID, "error": map[string]any{"code": -32600, "message": "no active turn to steer"}})
				next := app.receive("turn/start")
				if !strings.Contains(string(next.Params), `"clientUserMessageId":"persona-a2a-7-1"`) ||
					!strings.Contains(string(next.Params), `"text":"A peer's message"`) {
					t.Errorf("next turn params = %s", next.Params)
				}
				app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-2"}})
				app.onThread("item/completed", map[string]any{"turnId": "turn-2", "item": map[string]any{
					"type": "userMessage", "id": "next-input", "content": []map[string]string{{"type": "text", "text": "A peer's message"}},
				}})
				app.onThread("item/completed", map[string]any{"turnId": "turn-2", "item": map[string]string{
					"type": "agentMessage", "id": "next-reply", "text": "Full follow-up reply.", "phase": "final_answer",
				}})
				app.answer(next, map[string]any{"turn": map[string]string{"id": "turn-2"}})
			}()
			var started struct{ Session proto.Session }
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": dialect}, &started)
			if c := started.Session.Capabilities; c == nil || c.Harness == nil || !c.Harness.PersonaMcp {
				t.Fatalf("a thread whose app-server mounts Persona's MCP server does not say so: %+v", c)
			}
			id := started.Session.SessionID
			callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Begin", "client_msg_id": "first"}, nil)
			var sent map[string]any
			callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "A peer's message",
				"client_msg_id": "persona-a2a-7-1"}, &sent)
			if sent["accepted"] != true || sent["delivered"] != "sent" {
				t.Fatalf("send while the turn ended = %v", sent)
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			var history struct{ Items []proto.Item }
			callFixture(t, ctx, node, "session.items", map[string]string{"session_id": id}, &history)
			var prose []string
			for _, item := range history.Items {
				if item.Kind == proto.KindText {
					prose = append(prose, item.Text)
				}
			}
			if got := strings.Join(prose, "|"); got != "First reply, with its final words.|A peer's message|Full follow-up reply." {
				t.Fatalf("transcript after follow-up = %q", got)
			}
		})
	}
}

func TestExplicitSteerNeverStartsANewTurn(t *testing.T) {
	t.Parallel()
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			node, app := companionOnFixture(t, ctx, dialect)
			go func() {
				app.startedThread()
				start := app.receive("turn/start")
				app.answer(start, map[string]any{"turn": map[string]string{"id": "turn-1"}})
				steer := app.receive("turn/steer")
				app.write(map[string]any{"id": steer.ID, "error": map[string]any{"code": -32600, "message": "no active turn to steer"}})
			}()
			var started struct{ Session proto.Session }
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": dialect}, &started)
			params := map[string]string{"session_id": started.Session.SessionID, "text": "Keep the active turn", "client_msg_id": "explicit"}
			assertRefused := func(code string) {
				t.Helper()
				err := node.Call(ctx, proto.MethodSessionSteer, params, nil)
				var refused *rpc.Error
				if !errors.As(err, &refused) || refused.Code != code || string(refused.Data) != `{"delivered":"none"}` {
					t.Fatalf("explicit steer = %v, want %s without delivery", err, code)
				}
			}
			assertRefused("no_active_turn")
			callFixture(t, ctx, node, "session.send", map[string]string{"session_id": started.Session.SessionID, "text": "Start"}, nil)
			assertRefused("app_server_rejected")
		})
	}
}

// A compact or review turn, or one answering under another output schema, takes no steered input. The app-server
// accepted nothing, so an ordinary send is refused as busy and waits for the turn's end like a send to any running
// turn; an explicit steer keeps its refusal.
func TestASendIntoATurnThatCannotBeSteeredIsRefusedAsBusy(t *testing.T) {
	t.Parallel()
	for _, refusal := range []string{"cannot steer a compact turn", "cannot steer a review turn", "active turn uses a different output schema"} {
		for _, dialect := range []string{"codex"} {
			t.Run(dialect+"/"+refusal, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				node, app := companionOnFixture(t, ctx, dialect)
				go func() {
					app.startedThread()
					app.answer(app.receive("turn/start"), map[string]any{"turn": map[string]string{"id": "turn-1"}})
					for range 2 {
						steer := app.receive("turn/steer")
						app.write(map[string]any{"id": steer.ID, "error": map[string]any{"code": -32600, "message": refusal}})
					}
				}()
				var started struct{ Session proto.Session }
				callFixture(t, ctx, node, "session.start", map[string]string{"launcher": dialect}, &started)
				id := started.Session.SessionID
				callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Begin", "client_msg_id": "first"}, nil)
				refused := func(method, code string) {
					t.Helper()
					err := node.Call(ctx, method, map[string]string{"session_id": id, "text": "Follow up", "client_msg_id": "next-" + method}, nil)
					var re *rpc.Error
					if !errors.As(err, &re) || re.Code != code || string(re.Data) != `{"delivered":"none"}` {
						t.Fatalf("%s into a turn that cannot be steered = %v, want %s without delivery", method, err, code)
					}
				}
				refused("session.send", assistantwire.CodeConversationBusy)
				refused(proto.MethodSessionSteer, "app_server_rejected")
			})
		}
	}
}

// An archived thread refuses the send and explains how to restore it.
func TestASendToAnArchivedThreadIsRefusedAsNotDelivered(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	node, app := companionOnFixture(t, ctx, "codex")
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.startedThread()
		app.answer(app.receive("thread/archive"), map[string]any{})
	}()
	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex"}, &started)
	id := started.Session.SessionID
	callFixture(t, ctx, node, "session.archive", map[string]string{"session_id": id}, nil)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err := node.Call(ctx, "session.send", map[string]string{"session_id": id, "text": "Anyone there?", "client_msg_id": "late"}, nil)
	var refused *rpc.Error
	if !errors.As(err, &refused) || refused.Code != "unsupported" || string(refused.Data) != `{"delivered":"none"}` ||
		refused.Message == "" || refused.Message == "RPC session.send failed (unsupported)" {
		t.Fatalf("send to an archived thread = %v", err)
	}
}

func TestRestoredCompanionRetriesOnlyAnInputRejectedForItsUnloadedThread(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, missing, resumed, wantCode, mode, sandbox string
	}{
		{name: "writable reply", missing: "thread-main", resumed: "thread-main", mode: harnesspolicy.ModeReadOnly, sandbox: "workspaceWrite", wantCode: "app_server_rejected"},
		{name: "confirmed sandbox", missing: "thread-main", resumed: "thread-main", mode: harnesspolicy.ModeReadOnly, sandbox: "readOnly"},
		{name: "original thread", missing: "thread-main", resumed: "thread-main"},
		{name: "different resumed thread", missing: "thread-main", resumed: "another-thread", wantCode: "app_server_rejected"},
		{name: "different rejected thread", missing: "another-thread", wantCode: "app_server_rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			node, app := companionOnFixture(t, ctx, "codex")
			done := make(chan struct{})
			go func() {
				defer close(done)
				app.startedThread()
				app.answer(app.receive("thread/archive"), map[string]any{})
				app.answer(app.receive("thread/unarchive"), map[string]any{})
				first := app.receive("turn/start")
				app.write(map[string]any{"id": first.ID, "error": map[string]any{
					"code": -32600, "message": "thread not found: " + tc.missing,
				}})
				if tc.resumed == "" {
					return
				}
				reload := app.receive("thread/resume")
				if !strings.Contains(string(reload.Params), `"threadId":"thread-main"`) {
					t.Errorf("thread/resume addressed %s", reload.Params)
				}
				if tc.mode != "" {
					var policy struct{ ApprovalPolicy, Sandbox string }
					if json.Unmarshal(reload.Params, &policy) != nil || policy.ApprovalPolicy != "never" || policy.Sandbox != "read-only" {
						t.Errorf("resume lost policy: %s", reload.Params)
					}
				}
				app.answer(reload, map[string]any{"thread": map[string]string{"id": tc.resumed, "status": "idle"}, "approvalPolicy": "never", "sandbox": map[string]string{"type": tc.sandbox}})
				if tc.wantCode != "" {
					return
				}
				retry := app.receive("turn/start")
				if !bytes.Equal(first.Params, retry.Params) || !strings.Contains(string(retry.Params), `"clientUserMessageId":"followup"`) {
					t.Errorf("native input changed, first %s, retry %s", first.Params, retry.Params)
				}
				app.answer(retry, map[string]any{"turn": map[string]string{"id": "accepted-turn"}})
			}()
			var started struct{ Session proto.Session }
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex-relay", "permission_mode": tc.mode}, &started)
			session := map[string]string{"session_id": started.Session.SessionID}
			callFixture(t, ctx, node, "session.archive", session, nil)
			callFixture(t, ctx, node, "session.unarchive", session, nil)
			var sent map[string]any
			params := map[string]string{"session_id": started.Session.SessionID, "text": "Continue the original review", "client_msg_id": "followup"}
			err := node.Call(ctx, "session.send", params, &sent)
			if tc.wantCode == "" {
				if err != nil || sent["accepted"] != true {
					t.Fatalf("same-thread send = %v, %v", sent, err)
				}
				// A repeated client ID uses the receipt without another native call.
				callFixture(t, ctx, node, "session.send", params, &sent)
			} else {
				var refused *rpc.Error
				if !errors.As(err, &refused) || refused.Code != tc.wantCode || string(refused.Data) != string(notDelivered) {
					t.Fatalf("send = %v, want %s with no delivery", err, tc.wantCode)
				}
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestCompanionDoesNotResumeOrReplayAfterLosingTheNativeSendReply(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	node, app := companionOnFixture(t, ctx, "codex")
	go func() {
		app.startedThread()
		app.receive("turn/start")
		_ = app.stream.Close()
	}()
	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex-relay"}, &started)
	err := node.Call(ctx, "session.send", map[string]string{
		"session_id": started.Session.SessionID, "text": "Continue the original review", "client_msg_id": "unknown",
	}, nil)
	var failure *rpc.Error
	if !errors.As(err, &failure) || failure.Code != "delivery_unknown" || string(failure.Data) != `{"delivered":"unknown"}` || failure.Message == "" {
		t.Fatalf("send after connection loss = %v (%s), want delivery_unknown that says so in its words and in delivered", err, failure.Data)
	}
}

func TestCompanionSettingsAreAppliedOnTheNextNativeTurn(t *testing.T) {
	home := t.TempDir()
	const models = `{"client_version":"0.177.3","models":[{"slug":"fixture","context_window":200000},{"slug":"other-model","context_window":500000}]}`
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ launcher, dialect, effort, wantEffort string }{
		{"codex", "codex", "", "future"}, {"codex-relay", "codex", "high", "high"},
	} {
		launcher, dialect := tc.launcher, tc.dialect
		t.Run(launcher, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			node, app := companionOnFixture(t, ctx, dialect)
			go func() {
				app.answer(app.receive("initialize"), ThreadContextSource{Home: home, UserAgent: "fixture/0.177.3"})
				app.receive("initialized")
				app.answer(app.receive("thread/start"), map[string]any{"thread": map[string]string{"id": "thread-main"}, "model": "fixture"})
				app.answer(app.receive("config/read"), map[string]any{"config": map[string]any{}})
				first := app.receive("turn/start")
				if !strings.Contains(string(first.Params), `"model":"other-model"`) ||
					!strings.Contains(string(first.Params), `"effort":"`+tc.wantEffort+`"`) ||
					dialect == "codex" && (!strings.Contains(string(first.Params), `"approvalPolicy":"never"`) ||
						!strings.Contains(string(first.Params), `"sandboxPolicy":{"type":"dangerFullAccess"}`)) {
					t.Errorf("turn/start params = %s", first.Params)
				}
				app.answer(first, map[string]any{"turn": map[string]string{"id": "next-turn"}, "model": "other-model", "reasoningEffort": tc.wantEffort})
			}()
			var started struct{ Session proto.Session }
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": launcher}, &started)
			if dialect == "codex" && started.Session.PermissionMode != proto.ModeBypass {
				t.Fatalf("default Codex permission mode = %q", started.Session.PermissionMode)
			}
			id := started.Session.SessionID
			var modes struct {
				Pending *proto.PendingSwitch `json:"pending_switch"`
			}
			callFixture(t, ctx, node, "session.modes", map[string]string{"session_id": id, "model": "other-model", "effort": "future"}, &modes)
			if modes.Pending == nil || modes.Pending.Model != "other-model" || modes.Pending.Launcher != launcher || modes.Pending.Effort != "future" {
				t.Fatalf("settings receipt = %+v", modes.Pending)
			}
			if dialect == "codex" {
				callFixture(t, ctx, node, "session.modes", map[string]string{"session_id": id, "permission_mode": proto.ModeBypass}, nil)
			}
			var row proto.Session
			callFixture(t, ctx, node, "session.info", map[string]string{"session_id": id}, &row)
			if row.Model != "fixture" || contextpolicy.Project(row).ContextWindow != 200000 || row.PendingSwitch == nil || dialect == "codex" && row.PermissionMode != proto.ModeBypass {
				t.Fatalf("current turn was overwritten before the next input: %+v", row)
			}
			callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Continue", "client_msg_id": "pick-1", "effort": tc.effort}, nil)
			row = proto.Session{}
			callFixture(t, ctx, node, "session.info", map[string]string{"session_id": id}, &row)
			if row.Model != "other-model" || row.Effort != tc.wantEffort || row.PendingSwitch != nil {
				t.Fatalf("new model and effort not confirmed: model=%q effort=%q pending=%v", row.Model, row.Effort, row.PendingSwitch)
			}
			if got := contextpolicy.Project(row); got.ContextWindow != 500000 || got.LimitTokens != 0 {
				t.Fatalf("window after the switch and before usage = %+v", got)
			}
		})
	}
}

func TestCommandOutputStaysInsideItsToolAndGoalClearIsRecognized(t *testing.T) {
	r := NewRuntime(Config{Clock: clockFixture{}})
	s := r.newSession(Profile{Name: "fixture"}, "/work")
	p := &companion{r: r}
	var item nativeItem
	if err := json.Unmarshal([]byte(`{"id":"command","type":"commandExecution","processId":"foreground-process","command":"printf result","status":"completed","exitCode":0,"aggregatedOutput":"result one\nresult two"}`), &item); err != nil {
		t.Fatal(err)
	}
	if !p.projectLocked(s, "turn", item, false) {
		t.Fatal("native command was not recognized")
	}
	hasResult := false
	for _, it := range s.items {
		if it.Kind == proto.KindNotice && strings.Contains(it.Text, "result one") {
			t.Fatal("stdout appeared as a notice")
		}
		hasResult = hasResult || it.Kind == proto.KindToolResult && it.ToolUseID == "command" && strings.Contains(it.Text, "result two")
	}
	if !hasResult || len(s.row.Background) != 0 || len(s.row.BackgroundEnded()) != 0 {
		t.Fatal("foreground output was not attached to its command")
	}
	s.row.Goal = &proto.GoalInfo{Objective: "Check behavior"}
	if reason := p.notificationLocked(s, "thread/goal/cleared", nativeEvent{}); reason != "" || s.row.Goal != nil {
		t.Fatalf("goal clear: %q, %+v", reason, s.row.Goal)
	}
}

func TestBackgroundOwnershipSurvivesACompletedTurnAndIgnoresLatePolls(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{Clock: clockFixture{}})
	s := r.newSession(Profile{Name: "fixture"}, "/work")
	s.turn = "turn"
	p := &companion{r: r}
	p.projectLocked(s, "turn", nativeItem{ID: "command", Type: "commandExecution", ProcessID: "worker", Status: "inProgress", Background: true}, true)
	e := nativeEvent{}
	e.Turn.ID, e.Turn.Status = "turn", "completed"
	p.notificationLocked(s, "turn/completed", e)
	if s.turn != "" || s.snapshot().Status != proto.StatusIdle || len(s.row.Background) != 1 {
		t.Fatalf("turn completion discarded a running command: %+v", s.row)
	}
	p.notificationLocked(s, "process/exited", nativeEvent{Handle: "worker", Status: "exited"})
	p.notificationLocked(s, "item/commandExecution/terminalInteraction", nativeEvent{ProcessID: "worker"})
	p.projectLocked(s, "turn", nativeItem{ID: "poll", Type: "terminalInteraction", ProcessID: "orphan"}, false)
	if len(s.row.Background) != 0 || s.row.BackgroundWorking || len(s.row.BackgroundEnded()) != 1 {
		t.Fatalf("terminal polling resurrected background work: %+v", s.row)
	}
}

func TestNativeCommandHandleSurvivesYieldButOrdinaryCommandsNeverEnterBackground(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{Clock: clockFixture{}})
	s := r.newSession(Profile{Name: "fixture"}, "/work")
	p := &companion{r: r}
	exit := 0
	p.projectLocked(s, "turn", nativeItem{ID: "foreground", Type: "commandExecution", ProcessID: "foreground-pty", Status: "inProgress"}, true)
	p.projectLocked(s, "turn", nativeItem{ID: "foreground", Type: "commandExecution", ProcessID: "foreground-pty", Status: "completed", ExitCode: &exit}, false)
	if len(s.row.Background) != 0 || len(s.row.BackgroundEnded()) != 0 {
		t.Fatalf("ordinary command entered background: %+v", s.row.Background)
	}
	p.projectLocked(s, "turn", nativeItem{ID: "yield", Type: "commandExecution", ProcessID: "ongoing-pty", Status: "completed", Command: "serve"}, false)
	if len(s.row.Background) != 1 || s.row.Background[0].ID != "ongoing-pty" {
		t.Fatalf("yield lost the native handle: %+v", s.row.Background)
	}
	p.notificationLocked(s, "process/exited", nativeEvent{Handle: "ongoing-pty", Status: "exited", ExitCode: &exit})
	if len(s.row.Background) != 0 || len(s.row.BackgroundEnded()) != 1 || s.row.BackgroundEnded()[0].Command != "serve" {
		t.Fatalf("exit did not close the original task: %+v", s.row.BackgroundEnded())
	}
}

func TestInterruptCancelsAStartingTurnAndFencesItsLateFrames(t *testing.T) {
	t.Parallel()
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			states := make(chan proto.Session, 32)
			node, app := companionOnFixture(t, ctx, dialect, func(method string, raw json.RawMessage) {
				if method == "runtime.sessions" {
					var out struct{ Sessions []proto.Session }
					if json.Unmarshal(raw, &out) == nil && len(out.Sessions) == 1 {
						states <- out.Sessions[0]
					}
				}
			})
			first, stopAccepted, late := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				app.startedThread()
				send := app.receive("turn/start")
				app.onThread("thread/status/changed", map[string]any{"status": "active"})
				close(first)
				<-stopAccepted
				app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "stopped-turn"}})
				stop := app.receive("turn/interrupt")
				if !strings.Contains(string(stop.Params), `"turnId":"stopped-turn"`) {
					t.Errorf("native interrupt = %s", stop.Params)
				}
				app.answer(stop, map[string]any{})
				next := app.receive("turn/start")
				if !strings.Contains(string(next.Params), `"text":"Follow-up"`) {
					t.Errorf("next input = %s", next.Params)
				}
				app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "new-turn"}})
				app.answer(next, map[string]any{"turn": map[string]string{"id": "new-turn"}})
				app.answer(send, map[string]any{"turn": map[string]string{"id": "stopped-turn"}})
				app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "stopped-turn"}})
				app.onThread("item/completed", map[string]any{"turnId": "stopped-turn", "item": map[string]string{
					"type": "agentMessage", "id": "old-answer", "text": "Must stay hidden",
				}})
				app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "stopped-turn"}})
				app.onThread("thread/settings/updated", map[string]any{"threadSettings": map[string]string{"model": "after-late-frames"}})
				close(late)
			}()
			finish := func() {
				select {
				case <-stopAccepted:
				default:
					close(stopAccepted)
				}
			}
			defer finish()
			var started struct{ Session proto.Session }
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": dialect}, &started)
			id := started.Session.SessionID
			old := make(chan error, 1)
			go func() {
				old <- node.Call(ctx, "session.send", map[string]string{"session_id": id, "text": "Original"}, nil)
			}()
			select {
			case <-first:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			waitState := func(ctx context.Context, status string) proto.Session {
				t.Helper()
				for {
					select {
					case state := <-states:
						if state.Status == status {
							return state
						}
					case <-ctx.Done():
						t.Fatalf("missing %s state: %v", status, ctx.Err())
					}
				}
			}
			waitState(ctx, proto.StatusWorking)
			start := time.Now()
			stopCtx, done := context.WithTimeout(ctx, 200*time.Millisecond)
			defer done()
			var reply struct{ Settled bool }
			callFixture(t, stopCtx, node, "session.interrupt", map[string]string{"session_id": id}, &reply)
			if !reply.Settled {
				t.Fatal("interrupt did not settle locally")
			}
			idleCtx, idleDone := context.WithDeadline(ctx, start.Add(300*time.Millisecond))
			defer idleDone()
			if row := waitState(idleCtx, proto.StatusIdle); !row.TurnInterrupted {
				t.Fatal("the interrupted foreground turn was not recorded")
			}
			select {
			case err := <-old:
				if err == nil {
					t.Fatal("interrupted Send still succeeded")
				}
			case <-idleCtx.Done():
				t.Fatal("interrupt did not cancel Send")
			}
			finish()
			callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Follow-up"}, nil)
			select {
			case <-late:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			for {
				select {
				case info := <-states:
					if info.Model != "after-late-frames" {
						continue
					}
					if info.Status != proto.StatusWorking || info.TurnInterrupted || info.Facets == nil ||
						info.Facets.Turn == nil || info.Facets.Turn.ID != "new-turn" {
						t.Fatalf("late old frames altered the new turn: %s %+v", info.Status, info.Facets)
					}
				case <-ctx.Done():
					t.Fatal("native stream did not reach the marker following the late frames")
				}
				break
			}
			var history struct{ Items []proto.Item }
			callFixture(t, ctx, node, "session.items", map[string]string{"session_id": id}, &history)
			for _, item := range history.Items {
				if item.Text == "Must stay hidden" {
					t.Fatal("interrupted turn published late output")
				}
			}
		})
	}
}

func (p *companion) notificationLocked(s *companionSession, method string, e nativeEvent) string {
	reason, _, _ := p.notificationWithRecoveryLocked(s, method, e)
	return reason
}

func TestSpeedReachesThreadTurnAndRuntimeUpdates(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	node, app := companionOnFixture(t, ctx, "codex")
	go func() {
		app.answer(app.receive("initialize"), map[string]any{})
		app.receive("initialized")
		assert := func(method, tier string) Message {
			req := app.receive(method)
			var p struct{ ServiceTier string }
			if json.Unmarshal(req.Params, &p) != nil || p.ServiceTier != tier {
				t.Errorf("%s got %s, want %s", method, req.Params, tier)
			}
			return req
		}
		app.answer(assert("thread/start", "priority"), json.RawMessage(`{"thread":{"id":"thread-main"},"model":"fixture","serviceTier":"priority"}`))
		app.answer(app.receive("model/list"), json.RawMessage(`{"data":[{"model":"fixture","serviceTiers":[{"id":"priority","name":"Fast"}]}]}`))
		app.answer(assert("turn/start", "priority"), json.RawMessage(`{"turn":{"id":"one"}}`))
		app.answer(assert("thread/settings/update", "default"), map[string]any{})
	}()
	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex", "prompt": "Hello", "speed": "fast"}, &started)
	row := started.Session
	if row.ServiceTier != "priority" || len(row.ServiceTiers) != 2 {
		t.Fatalf("speed missing: %v %+v", row.ServiceTier, row.ServiceTiers)
	}
	callFixture(t, ctx, node, "session.speed", map[string]string{"session_id": row.SessionID, "service_tier": "default"}, nil)
}
