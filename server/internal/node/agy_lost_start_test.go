package node

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// ask reads session agyMain over the node's connection, as the Manager does for a start whose answer it lost: "listed",
// or the reason of the not_found.
func (m *agyMachine) ask() string {
	m.t.Helper()
	err := m.manager.Call(m.t.Context(), "session.items", map[string]any{"session_id": agyMain, "limit": 1}, nil)
	if err == nil {
		return "listed"
	}
	if rpcCode(err) != proto.CodeNotFound {
		m.t.Fatalf("the Manager got %v, want a page or not_found", err)
	}
	return notFoundReason(err)
}

// want asks once what was said before is forgotten (runtimeRegistry.unclaim).
func (m *agyMachine) want(reason, when string) {
	m.t.Helper()
	time.Sleep(time.Minute + time.Second)
	if got := m.ask(); got != reason {
		m.t.Fatalf("%s: %q, want %q", when, got, reason)
	}
}

// start is a start of the Manager's that waits only so long for its answer.
func (m *agyMachine) start(patience time.Duration, launcher string) error {
	ctx, cancel := context.WithTimeout(m.t.Context(), patience)
	defer cancel()
	return m.manager.Call(ctx, "session.start", map[string]any{"cwd": filepath.Join(m.home, "work"), "launcher": launcher,
		"session_id": agyMain, "prompt": "Check the example workspace."}, nil)
}

// The Manager holds a task's seat for an Antigravity start whose answer it lost, and asks the computer about it. Over the
// node's own connection the runtime says that there is no Agent and will be none, and only once it is so.
func TestTheManagerHearsThatALostAgyStartLeftNoAgent(t *testing.T) {
	m := newAgyMachine(t)
	synctest.Test(t, func(t *testing.T) {
		m.t = t
		m.host()
		m.generation("v1", noderunner.Installed()).dial()
		m.want(proto.NotFoundUnknownSession, "a start that never reached the computer")
		if got := m.ask(); got != "" {
			t.Fatalf("what it said before was given again as proof: %q", got)
		}
		time.Sleep(time.Minute + time.Second)
		var refusal *rpc.Error
		if err := m.manager.Call(t.Context(), "session.send", map[string]any{"session_id": agyMain, "text": "hello"}, nil); !errors.As(err, &refusal) ||
			refusal.Code != proto.CodeNotFound || len(refusal.Data) != 0 {
			t.Fatalf("a message to it: %#v, want a plain not_found", err)
		}

		m.opensIn(3 * time.Minute)
		if err := m.start(10*time.Second, "agy"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the answer was not lost: %v", err)
		}
		m.want("", "the start waits for its server")
		time.Sleep(harness.SessionOpenTimeout)
		if open := m.open(); len(open) != 0 {
			t.Fatalf("%d servers outlived the start", len(open))
		}
		m.want(proto.NotFoundUnknownSession, "the start failed, and nobody heard")

		m.opensIn(20 * time.Second)
		if err := m.start(10*time.Second, "agy"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the answer was not lost: %v", err)
		}
		m.want("listed", "the Agent came up, and nobody heard")
	})
}

// The runtime cannot know what only the node does: a record of the session, records that have not come from the hub yet,
// or a start that has not left the node.
func TestTheNodeKeepsBackWhatTheAgyRuntimeCannotKnow(t *testing.T) {
	m := newAgyMachine(t)
	synctest.Test(t, func(t *testing.T) {
		m.t = t
		m.host()
		m.generation("v1", noderunner.Installed()).dial()

		m.n.stateReady = make(chan struct{})
		m.want("", "the node's records have not come")
		close(m.n.stateReady)
		m.want(proto.NotFoundUnknownSession, "the node's records have come")

		release := make(chan struct{})
		m.pull = func() (any, error) {
			<-release
			return nil, &rpc.Error{Code: "launcher_out_of_scope", Message: "not for this computer"}
		}
		m.n.setCatalog([]proto.ManagedLauncher{{Name: "agy-work", Agent: "agy", Withheld: true}})
		started := make(chan error, 1)
		go func() { started <- m.start(10*time.Minute, "agy-work") }()
		m.want("", "the start waits in the node")
		time.Sleep(time.Minute + time.Second)
		next, _ := testNode(t) // the hub comes back on another connection, which has a Node of its own
		m.rh.attach(next)
		if _, err := next.handle(t.Context(), "session.items", json.RawMessage(`{"session_id":"`+agyMain+`","limit":1}`)); rpcCode(err) != proto.CodeNotFound || notFoundReason(err) != "" {
			t.Fatalf("the start waits in the node of the connection before: %v", err)
		}
		m.rh.attach(m.n)
		close(release)
		if err := <-started; err == nil {
			t.Fatal("the launcher ran without its settings")
		}
		m.want(proto.NotFoundUnknownSession, "the start ended in the node")

		m.n.state.Put(agyMain, sessions.Record{Launcher: "agy", Cwd: filepath.Join(m.home, "work"), StartedAt: time.Now().Add(-time.Hour).UTC()})
		m.want("", "the node has a record of it")
	})
}

// During an update two runners are alive. The older one may be at the start whether or not it has found the new host, so
// the installed one speaks for the computer only when it is alone.
func TestAnAgyStartIsNotRuledOutWhileAnotherRunnerLives(t *testing.T) {
	m := newAgyMachine(t)
	synctest.Test(t, func(t *testing.T) {
		m.t = t
		m.host()
		older := m.generation("v1", "build-1")
		older.dial()
		m.want(proto.NotFoundUnknownSession, "one runner")
		m.opensIn(3 * time.Minute)
		if err := m.start(time.Second, "agy"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the answer was not lost: %v", err)
		}
		m.generation("v2", noderunner.Installed()).dial()
		m.rh.generationPass(t.Context())
		if _, draining := older.drv.Held(); !draining {
			t.Fatal("the older runner was not told to drain")
		}
		m.want("", "the older runner is at the start")
		older.cut()
		m.want("", "the older runner lost the host")
		time.Sleep(harness.SessionOpenTimeout)
		older.end()
		m.want(proto.NotFoundUnknownSession, "the installed runner is alone, and the start had failed")
	})
}

// A runner that is killed in the middle of a start leaves the launch record of its server. The next one knows nothing of
// the start itself, and does not take that for proof.
func TestARestartedAgyRunnerDoesNotRuleOutTheStartItInterrupted(t *testing.T) {
	m := newAgyMachine(t)
	synctest.Test(t, func(t *testing.T) {
		m.t = t
		m.host()
		killed := m.generation("v1", noderunner.Installed())
		killed.disowns = func(string) error { return errors.New("killed") }
		killed.dial()
		m.opensIn(time.Minute)
		if err := m.start(time.Second, "agy"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the answer was not lost: %v", err)
		}
		killed.end()
		m.generation("v2", noderunner.Installed()).dial()
		m.want("", "after the restart")
		raw, _ := json.Marshal(map[string]any{"session_id": agyMain})
		if _, err := m.n.handle(t.Context(), "session.items", raw); notFoundReason(err) != "" {
			t.Fatalf("asked again: %v", err)
		}
	})
}

// lostStarts is the Manager's way to the computer, over the node's own connection. It refuses the first start, and loses
// the answer to each one after that.
type lostStarts struct {
	schedulePromptHub
	mu     sync.Mutex
	starts []string // the session each one asked for
}

func (h *lostStarts) asked() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.starts)
}

func (h *lostStarts) DeviceCall(ctx context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	if p.Method != assistant.DeviceSessionStart {
		return h.schedulePromptHub.DeviceCall(ctx, p)
	}
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(p.Params, &in); err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.starts = append(h.starts, in.SessionID)
	first := len(h.starts) == 1
	h.mu.Unlock()
	if first {
		return nil, &rpc.Error{Code: "launcher_out_of_scope", Message: "not yet"}
	}
	go func() { _, _ = h.schedulePromptHub.DeviceCall(context.WithoutCancel(ctx), p) }()
	return nil, rpc.ErrDropped
}

// The whole way, with the real Manager, node, runner host and runtime. A plan gives an existing task a new Agent, and the
// answer to its start is lost. The Manager keeps the seat for that Agent while it can still come up. Then the task has
// it, or shows a start that failed and can be tried again. Nothing is started twice.
func TestAManagersLostAgyStartSettlesByWhatTheComputerSays(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opens time.Duration // how long the server takes
		comes bool
	}{
		{"no Agent came up", 3 * time.Minute, false},
		{"the Agent came up", 90 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			find := findAgyExecutable
			findAgyExecutable = func() string { return "agy" } // installed: the node offers its launcher
			t.Cleanup(func() { findAgyExecutable = find })
			m := newAgyMachine(t)
			m.opensIn(tc.opens)
			synctest.Test(t, func(t *testing.T) {
				m.t = t
				m.host()
				m.n.machineID = "box"
				m.generation("v1", noderunner.Installed()).dial()
				const chat = "22222222-2222-4333-8444-555555555555"
				m.n.state.Put(chat, sessions.Record{Launcher: "claude", Cwd: identity.AssistantDir(m.home), StartedAt: time.Now().Add(-time.Hour).UTC()})
				hub := &lostStarts{schedulePromptHub: schedulePromptHub{node: m.n, wire: m.manager}}
				service := assistant.New(assistant.Options{Hub: hub})
				request := func(method, route, body string) []byte {
					t.Helper()
					rec := httptest.NewRecorder()
					service.ServeHTTP(rec, httptest.NewRequest(method, route, strings.NewReader(body)).WithContext(t.Context()))
					if rec.Code != http.StatusOK {
						t.Fatalf("%s %s: %d %s", method, route, rec.Code, rec.Body)
					}
					return rec.Body.Bytes()
				}
				type agent struct {
					SessionID  string `json:"session_id"`
					StartError string `json:"start_error"`
				}
				type todo struct {
					ID         string  `json:"id"`
					StartError string  `json:"start_error"`
					Agents     []agent `json:"agents"`
				}
				task := func() todo {
					t.Helper()
					var list struct {
						Todos []todo `json:"todos"`
					}
					if err := json.Unmarshal(request(http.MethodGet, "/api/v1/todos", ""), &list); err != nil || len(list.Todos) != 1 {
						t.Fatalf("todos: %+v, %v", list, err)
					}
					return list.Todos[0]
				}
				plan := func(todoID string) {
					t.Helper()
					args := map[string]any{"title": "Check the example", "prompt": "Check the example workspace.", "machine": "box",
						"cwd": filepath.Join(m.home, "work"), "done_when": []string{"The example is checked"}}
					if todoID != "" {
						args["todo_id"] = todoID
					}
					raw, _ := json.Marshal(map[string]any{"tasks": []any{args}})
					if res := service.Tool(t.Context(), assistant.ToolCall{Name: "task_plan", MachineID: "box", SessionID: chat, Arguments: raw}); res.IsError {
						t.Fatalf("plan: %+v", res.Content)
					}
				}
				plan("")
				time.Sleep(time.Second)
				refused := task()
				if refused.StartError == "" {
					t.Fatalf("the first start was not refused: %+v", refused)
				}

				plan(refused.ID)
				time.Sleep(time.Minute)
				starts := hub.asked()
				if got := task(); len(starts) != 2 || !strings.HasPrefix(starts[1], "agy-") || got.StartError != "" {
					t.Fatalf("while the start runs: %+v, starts %q", got, starts)
				}
				time.Sleep(6 * time.Minute)
				told := ""
				if !tc.comes {
					told = i18n.T(i18n.Default, "assistant-tasks.start_not_recorded", i18n.Args{"machine": "box"})
				}
				got := task()
				seated := slices.ContainsFunc(got.Agents, func(a agent) bool { return a.SessionID == starts[1] && a.StartError == "" })
				if len(hub.asked()) != 2 || seated != tc.comes || got.StartError != told {
					t.Fatalf("settled as %+v, starts %q; want the Agent seated %t, or %q", got, hub.asked(), tc.comes, told)
				}
				if open := len(m.open()); open != map[bool]int{true: 1}[tc.comes] {
					t.Fatalf("%d servers run", open)
				}
			})
		})
	}
}

// After a host replacement the runner that is already draining can reconnect
// last, before the host has repeated runtime.drain.
func TestTaskPlanStartsOnTheInstalledRunnerAfterReconnect(t *testing.T) {
	t.Run("active", func(t *testing.T) { taskPlanAfterReconnect(t, false) })
	t.Run("rollback", func(t *testing.T) { taskPlanAfterReconnect(t, true) })
}

func taskPlanAfterReconnect(t *testing.T, rollback bool) {
	find := findAgyExecutable
	findAgyExecutable = func() string { return "agy" }
	t.Cleanup(func() { findAgyExecutable = find })
	m := newAgyMachine(t)
	synctest.Test(t, func(t *testing.T) {
		m.t = t
		m.host()
		m.n.machineID = "box"
		old := m.generation("v1", "previous")
		current := m.generation("v2", noderunner.Installed())
		if rollback {
			current.drv.Drain(true)
		}
		current.dial()
		old.dial()
		old.drv.Drain(true)
		synctest.Wait()
		if rollback {
			if !current.h.isDraining() {
				t.Fatal("the new host lost the runner's drain state")
			}
			m.rh.generationPass(t.Context())
		}

		const chat = "22222222-2222-4333-8444-555555555555"
		m.n.state.Put(chat, sessions.Record{Launcher: "claude", Cwd: identity.AssistantDir(m.home), StartedAt: time.Now().Add(-time.Hour).UTC()})
		service := assistant.New(assistant.Options{Hub: schedulePromptHub{node: m.n, wire: m.manager}})
		args, _ := json.Marshal(map[string]any{"tasks": []any{map[string]any{
			"title": "Check the example", "prompt": "Check the example workspace.", "machine": "box",
			"cwd": filepath.Join(m.home, "work"), "done_when": []string{"The example is checked"},
		}}})
		if res := service.Tool(t.Context(), assistant.ToolCall{Name: "task_plan", MachineID: "box", SessionID: chat, Arguments: args}); res.IsError {
			t.Fatalf("plan: %+v", res.Content)
		}
		time.Sleep(time.Second)
		get := func(route string, dst any) {
			t.Helper()
			rec := httptest.NewRecorder()
			service.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil).WithContext(t.Context()))
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), dst) != nil {
				t.Fatalf("%s: %d %s", route, rec.Code, rec.Body)
			}
		}
		var health struct{ Records []assistant.LauncherHealth }
		get("/api/v1/launchers/health?machine=box&state=failing", &health)
		if len(health.Records) != 0 {
			t.Errorf("runner rollover counted against the launcher: %+v", health.Records)
		}
		var list struct{ Todos []assistant.Todo }
		get("/api/v1/todos", &list)
		if len(list.Todos) != 1 {
			t.Fatalf("got %d tasks", len(list.Todos))
		}
		task, open := list.Todos[0], m.open()
		if task.StartError != "" || task.StartFailedAt != nil || len(task.Agents) != 1 || len(open) != 1 ||
			open[0].gen != "v2" || task.Agents[0].SessionID != open[0].id || len(m.toolless()) != 0 {
			t.Fatalf("start error %q, agents %v, open servers %d, missing tools %v", task.StartError, task.Agents, len(open), m.toolless())
		}
	})
}
