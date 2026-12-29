package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type startDevices struct {
	*mirrorDevices
	async bool
}

func (d startDevices) NodeAnnounced(machine, capability string) bool {
	return machine == "box" && capability == nodeproto.RuntimeAsyncStart && d.async
}

// The manager sees the node's announcement directly. The hub has no copy.
// Losing the HTTP answer and repeating its operation must not repeat the input.
func TestSessionStartResolvedAcknowledgementReplay(t *testing.T) {
	for _, tc := range []struct {
		name, launcher, agent, source string
		capable, resume, pending      bool
	}{
		{"default changes engine", "alias", "agy", "path", true, false, true},
		{"no runtime capability", "alias", "agy", "path", false, false, false},
		{"old terminal has an early ID", "local", "claude", "path", false, false, true},
		{"runtime needs its capability", "local", "claude", "claude", false, false, false},
		{"terminal needs a thread", "local", "codex", "path", false, false, false},
		{"runtime supplies its own ID", "remote", "other", "plugin", true, false, false},
		{"desktop import", "codex-app", "codex", "codex_app", true, false, false},
		{"resume", "local", "codex", "path", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, srv, _ := newBusHub(t)
			putModel(t, h, "agent.new", assistantwire.ModelBinding{Provider: "launcher.missing"})
			ctx, lost := context.WithCancel(t.Context())
			defer lost()
			var starts atomic.Int32
			modelsNode(t, h, MachineConfig{ID: "box"}, func(method string, p map[string]any) (any, error) {
				switch method {
				case "launchers.list":
					return map[string]any{"launchers": []proto.Launcher{{Name: tc.launcher, AgentType: tc.agent, Source: tc.source}}}, nil
				case "session.start":
					starts.Add(1)
					if p["async"] != tc.pending || p["prompt"] != "Inspect this project" || (!tc.resume && (p["agent_type"] != tc.agent || p["launcher"] != tc.launcher)) {
						t.Errorf("resolved node request = %+v", p)
					}
					lost()
					return map[string]any{"session": proto.Session{SessionID: "one", Starting: tc.pending}}, nil
				case "session.send":
					t.Error("inline input sent again")
				}
				return map[string]any{}, nil
			})
			dialAssistant(t, h, srv.URL, false, func(o *assistant.BusOptions) { o.Devices = startDevices{mirrorOf(h), tc.capable} })
			observeSessionStartBudget(t, h.byID["box"], func(ctx context.Context, _ any) error {
				end, ok := ctx.Deadline()
				if !ok || tc.pending && time.Until(end) > 15*time.Second || !tc.pending && time.Until(end) < 165*time.Second {
					t.Errorf("time left = %s, pending = %v", time.Until(end), tc.pending)
				}
				return nil
			})
			body := `{"machine_id":"box","cwd":"/code","async":true,"prompt":"Inspect this project"`
			if tc.resume {
				body += `,"resume_session_id":"one"`
			} else if tc.source != "path" {
				body += `,"launcher":"` + tc.launcher + `"`
			}
			var answer string
			for _, parent := range []context.Context{ctx, t.Context()} {
				r := httptest.NewRequestWithContext(parent, http.MethodPost, "https://example.com/api/v1/sessions", strings.NewReader(body+"}"))
				r.RemoteAddr = "127.0.0.1:1234"
				r.Header.Set("Authorization", "Bearer "+h.cfg.Token)
				r.Header.Set("X-Persona-Op-Id", "00000000-0000-4000-8000-000000000001")
				w := httptest.NewRecorder()
				srv.Config.Handler.ServeHTTP(w, r)
				if w.Code != http.StatusOK || starts.Load() != 1 || (answer != "" && w.Body.String() != answer) {
					t.Fatalf("start = %d %s, calls = %d", w.Code, w.Body, starts.Load())
				}
				answer = w.Body.String()
			}
		})
	}
}
