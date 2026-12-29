package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestDesktopCreationBudgetIncludesImportAndFirstMessage(t *testing.T) {
	m := &Machine{}
	for _, launcher := range []string{"claude-desktop", "codex-app"} {
		for _, async := range []bool{true, false} {
			ack := m.legacyStartAck(map[string]any{"launcher": launcher, "async": async})
			if budget := startBudget(ack); budget-startResolutionLimit <= 165*time.Second {
				t.Fatalf("%s async=%v: budget %s cannot complete native creation", launcher, async, budget)
			}
		}
	}
	ack := m.legacyStartAck(map[string]any{"launcher": "claude", "async": true})
	if got := startBudget(ack); got != 15*time.Second {
		t.Fatalf("ordinary async startup budget changed: %s", got)
	}
}

func TestContextPolicySessionStartRelayPreservesRefusal(t *testing.T) {
	h := newTestHub(t)
	h.bus.idents = &memIdents{}
	mux := http.NewServeMux()
	h.busRoutes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	startReceiptNode(t, h, func(context.Context, json.RawMessage) (any, error) {
		t.Error("refused validation reached session.start")
		return nil, nil
	})
	m := h.byID["machine"]
	m.owner = "m-context"
	h.cfg.Machines = []MachineConfig{m.cfg}
	h.devices.assign, h.devices.assignRead = map[string]string{m.cfg.ID: m.owner}, true
	connectGuardManager(t, h, srv.URL, m.owner, func(method string, raw json.RawMessage) (any, error) {
		if method == assistantwire.MethodAgentStartParams {
			var in assistantwire.AgentStartParams
			if err := json.Unmarshal(raw, &in); err != nil || in.Params["context_policy"] == nil {
				t.Errorf("context request was dropped: %s (%v)", raw, err)
			}
			return nil, &rpc.Error{Code: "context_policy_out_of_range", Message: "invalid context window",
				Data: json.RawMessage(`{"field":"context_window_tokens","requested":0}`)}
		}
		return map[string]any{}, nil
	})
	r := httptest.NewRequest("POST", "/api/v1/sessions", strings.NewReader(
		`{"machine_id":"machine","cwd":"/code","launcher":"claude","context_policy":{"context_window_tokens":0}}`))
	w := httptest.NewRecorder()
	h.startSession(w, r)
	var got struct {
		Code    string `json:"code"`
		Details struct {
			Field     string `json:"field"`
			Requested *int   `json:"requested"`
		} `json:"details"`
	}
	if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		got.Code != "context_policy_out_of_range" || got.Details.Field != "context_window_tokens" ||
		got.Details.Requested == nil || *got.Details.Requested != 0 {
		t.Fatalf("refusal: %d %s", w.Code, w.Body)
	}
}

// Observe the hub's actual context before the RPC transport drops its deadline.
type sessionStartBudgetCaller struct {
	nodeCaller
	beforeStart func(context.Context, any) error
}

func (c *sessionStartBudgetCaller) Call(ctx context.Context, method string, params, out any) error {
	if method == "session.start" {
		if err := c.beforeStart(ctx, params); err != nil {
			return err
		}
	}
	return c.nodeCaller.Call(ctx, method, params, out)
}

func observeSessionStartBudget(t *testing.T, m *Machine, before func(context.Context, any) error) {
	t.Helper()
	m.mu.Lock()
	original := m.peer
	m.peer = &sessionStartBudgetCaller{nodeCaller: original, beforeStart: before}
	m.mu.Unlock()
	t.Cleanup(func() {
		m.mu.Lock()
		m.peer = original
		m.mu.Unlock()
	})
}

func TestSessionStartResolvedSyncKeepsNameAndCompletion(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(map[bool]string{false: "manager disables async", true: "fallback changes inferred type"}[fallback], func(t *testing.T) {
			h := newTestHub(t)
			h.bus.idents = &memIdents{}
			mux := http.NewServeMux()
			h.busRoutes(mux)
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			startReceiptNode(t, h, func(context.Context, json.RawMessage) (any, error) {
				return map[string]any{"session": proto.Session{SessionID: "created"}}, nil
			})
			m := h.byID["machine"]
			m.owner = "m-budget"
			h.cfg.Machines = []MachineConfig{m.cfg}
			h.devices.assign = map[string]string{m.cfg.ID: m.owner}
			h.devices.assignRead = true
			m.cfg.Launchers = []proto.Launcher{
				{Name: "old", AgentType: "claude"},
				{Name: "resolved", AgentType: "codex"},
			}
			resolvedAt := make(chan time.Time, 1)
			manager := connectGuardManager(t, h, srv.URL, m.owner, func(method string, raw json.RawMessage) (any, error) {
				if method == assistantwire.MethodAgentStartParams {
					var in assistantwire.AgentStartParams
					if err := json.Unmarshal(raw, &in); err != nil {
						return nil, err
					}
					if in.NameFrom != "" {
						t.Errorf("initial async resolution asked for name %q", in.NameFrom)
					}
					if fallback {
						in.Params["launcher"] = "resolved"
					} else {
						in.Params["async"] = false
					}
					resolvedAt <- time.Now()
					return map[string]any{"params": in.Params}, nil
				}
				return map[string]any{}, nil
			})
			events := make(chan string, 4)
			manager.mu.Lock()
			manager.onEvent = func(method string, _ json.RawMessage) {
				if method == assistantwire.EventStartEnded || method == assistantwire.EventModelUsed {
					events <- method
				}
			}
			manager.mu.Unlock()
			observed := false
			observeSessionStartBudget(t, m, func(ctx context.Context, raw any) error {
				observed = true
				params := raw.(map[string]any)
				if params["async"] != false {
					t.Errorf("synchronous start not normalized: %+v", params)
				}
				if fallback && params["agent_type"] != "codex" {
					t.Errorf("fallback retained old inferred type: %+v", params)
				}
				deadline, ok := ctx.Deadline()
				if resolved := <-resolvedAt; !ok || deadline.After(resolved.Add(startBudget(assistantwire.StartReady))) || time.Until(deadline) < 180*time.Second {
					t.Errorf("deadline %s should use the original start time and resolved synchronous budget", deadline)
				}
				return nil
			})
			r := httptest.NewRequest("POST", "/api/v1/sessions", strings.NewReader(`{"machine_id":"machine","cwd":"/code","launcher":"old","model":"chosen","async":true,"prompt":"hello"}`))
			w := httptest.NewRecorder()
			h.startSession(w, r)
			if w.Code != http.StatusOK || !observed {
				t.Fatalf("start = %d %s; observed=%v", w.Code, w.Body, observed)
			}
			seen := map[string]bool{}
			for len(seen) < 2 {
				select {
				case event := <-events:
					seen[event] = true
				case <-time.After(time.Second):
					t.Fatalf("synchronous completion events missing: %v", seen)
				}
			}
		})
	}
}

func TestSessionStartAgyUsesSynchronousBudget(t *testing.T) {
	for _, tc := range []struct {
		name, requested, resolved, agent string
		replyAt                          time.Duration
		wantOK                           bool
	}{
		{"named launcher", "agy", "agy", "", 20 * time.Second, true},
		{"manager resolved launcher", "", "agy-wrapper", "agy", 99 * time.Second, true},
		{"slow native handshake and cleanup", "", "agy-wrapper", "agy", 149 * time.Second, true},
		{"manager resolved launcher times out", "", "agy-wrapper", "agy", 196 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newTestHub(t)
				startReceiptNode(t, h, func(ctx context.Context, raw json.RawMessage) (any, error) {
					var params struct{ Launcher string }
					if err := json.Unmarshal(raw, &params); err != nil {
						return nil, err
					}
					if params.Launcher != tc.resolved {
						t.Errorf("node launcher = %q, want %q", params.Launcher, tc.resolved)
					}
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(tc.replyAt):
						return map[string]any{"session": proto.Session{SessionID: "created", Agent: "agy"}}, nil
					}
				})
				hubIn, managerOut := io.Pipe()
				managerIn, hubOut := io.Pipe()
				hubPeer, managerPeer := rpc.New("h", hubOut), rpc.New("m", managerOut)
				managerPeer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
					if method != assistantwire.MethodAgentStartParams {
						return nil, nil
					}
					var p assistantwire.AgentStartParams
					if err := json.Unmarshal(raw, &p); err != nil {
						return nil, err
					}
					// Time spent resolving counts toward the one deadline.
					time.Sleep(14 * time.Second)
					p.Params["launcher"] = tc.resolved
					if tc.agent != "" {
						p.Params["agent_type"] = tc.agent
					}
					return map[string]any{"params": p.Params}, nil
				}
				t.Cleanup(func() {
					hubPeer.Close(io.EOF)
					managerPeer.Close(io.EOF)
					_ = hubIn.Close()
					_ = managerIn.Close()
				})
				go hubPeer.Serve(t.Context(), hubIn)
				go managerPeer.Serve(t.Context(), managerIn)
				h.bus.mu.Lock()
				h.bus.current = map[string]*busConn{assistantwire.AssistantID: {peer: hubPeer}}
				h.bus.mu.Unlock()

				body, err := json.Marshal(map[string]any{
					"machine_id": "machine", "cwd": "/code", "launcher": tc.requested, "tab_name": "test", "async": true,
				})
				if err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest("POST", "/api/v1/sessions", strings.NewReader(string(body)))
				w := httptest.NewRecorder()
				startedAt := time.Now()
				h.startSession(w, r)
				if (w.Code == http.StatusOK) != tc.wantOK {
					t.Fatalf("start after %s = %d %s", time.Since(startedAt), w.Code, w.Body)
				}
				if elapsed := time.Since(startedAt); !tc.wantOK && elapsed != 195*time.Second {
					t.Fatalf("start timed out after %s, want 195s", elapsed)
				}
			})
		})
	}
}

type tabRenameObserver struct {
	nodeCaller
	params chan map[string]any
}

// A start's goal (POST /api/v1/sessions) reaches the node's session.start, where the node sets it after the first
// message: the route does not drop the documented field.
func TestSessionStartForwardsTheGoal(t *testing.T) {
	h := newTestHub(t)
	connectAssistant(t, h)
	var gotGoal string
	startReceiptNode(t, h, func(_ context.Context, params json.RawMessage) (any, error) {
		var in struct {
			Goal string `json:"goal"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		gotGoal = in.Goal
		return map[string]any{"session": proto.Session{SessionID: "created"}}, nil
	})
	body, err := json.Marshal(map[string]any{
		"machine_id": "machine", "cwd": "/code", "launcher": "claude", "prompt": "fix the build", "tab_name": "t",
		"goal": "CI is green",
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/v1/sessions", strings.NewReader(string(body)))
	w := httptest.NewRecorder()
	h.startSession(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("start = %d %s", w.Code, w.Body)
	}
	if gotGoal != "CI is green" {
		t.Fatalf("the node got goal %q", gotGoal)
	}
}
