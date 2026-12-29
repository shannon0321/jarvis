package assistant

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func testSourcePermission(session, name string, args json.RawMessage, class string) proto.SourcePermission {
	return proto.SourcePermission{At: time.Now().UTC(), Session: session, Generation: "synthetic-process-1", Class: class, Digest: proto.SourceCallDigest(name, args)}
}

type sourcePermissionExtension struct {
	ExtensionPort
	got proto.SourcePermission
}

// ConnectorTool: none of its tools is a connector's.
func (e *sourcePermissionExtension) ConnectorTool(string) bool { return false }

func (e *sourcePermissionExtension) CallTool(ctx context.Context, machine, session, name string, args json.RawMessage, assistant bool) (proto.ToolResult, bool) {
	e.got = devicewire.SourcePermissionFrom(ctx)
	return proto.TextResult("captured", false), true
}

func TestSourcePermissionNodeRequestBindsCallAndIgnoresToolArguments(t *testing.T) {
	ft := newFleetTest(t)
	ext := &sourcePermissionExtension{}
	ft.s.ext = ext
	args := json.RawMessage(`{"from_mode":"bypass","SOURCE_PERMISSION":{"class":"bypass"}}`)
	proof := testSourcePermission("sender", "demo_capture", args, "prompting")
	for _, tc := range []struct {
		name   string
		source proto.SourcePermission
		args   json.RawMessage
		want   string
	}{
		{"node proof", proof, args, "prompting"},
		{"arguments alone", proto.SourcePermission{}, args, ""},
		{"different call", proof, json.RawMessage(`{}`), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"name": "demo_capture", "session_id": "sender", "args": tc.args, "source_permission": tc.source})
			if _, handled, err := ft.s.NodeRequest(context.Background(), "mac", "mcp.call", raw); err != nil || !handled {
				t.Fatalf("call: %v %v", handled, err)
			}
			if ext.got.Class != tc.want {
				t.Fatalf("proof: %+v", ext.got)
			}
		})
	}
}

type sourcePermissionHub struct {
	Hub
	mu     sync.Mutex
	proofs []proto.SourcePermission
}

func (h *sourcePermissionHub) DeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, error) {
	if p.Method == DeviceSessionSend {
		h.mu.Lock()
		h.proofs = append(h.proofs, devicewire.SourcePermissionFrom(ctx))
		h.mu.Unlock()
	}
	return h.Hub.DeviceCall(ctx, p)
}

func TestSourcePermissionReportReachesLeaderAndRetryKeepsOriginalClass(t *testing.T) {
	s, f := newQuietService(t)
	h := &sourcePermissionHub{Hub: s.hub}
	s.hub = h
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	sid := w.Agents[0].SessionID
	raw := json.RawMessage(`{"kind":"blocked","text":"synthetic source needs a review"}`)
	proof := testSourcePermission(sid, "report_to_supervisor", raw, "bypass")
	ctx := devicewire.WithSourcePermission(context.Background(), proof)
	if r := s.agentTool(ctx, "box", sid, "report_to_supervisor", raw); r.IsError {
		t.Fatalf("report %+v", r)
	}
	waitFor(t, "attested report sent", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.proofs) > 0 })
	h.mu.Lock()
	got := h.proofs[0]
	h.mu.Unlock()
	if got != proof {
		t.Fatalf("report evidence changed: %+v", got)
	}
	// The source's current list now says default. A delayed/retried digest still
	// carries the original observation, not this list's new mode.
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Status: proto.StatusIdle, Agent: "claude", PermissionMode: "default"})
	lead := TodoAgent{MachineID: "box", SessionID: "s1"}
	kept := []superviseSignal{{Session: sid, SourcePermission: proof}}
	if err := s.sendToLeader(context.Background(), lead, "synthetic delayed report", kept, time.Minute); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if last := h.proofs[len(h.proofs)-1]; last != proof {
		t.Fatalf("retry recaptured class: %+v", last)
	}
}

func TestSourcePermissionJoinedReportsFailClosed(t *testing.T) {
	for _, classes := range [][2]string{{"bypass", ""}, {"", "bypass"}, {"bypass", "prompting"}, {"prompting", "bypass"}, {"bypass", "bypass"}} {
		t.Run(classes[0]+"-"+classes[1], func(t *testing.T) {
			a := superviseSignal{Session: "s1", Detail: "First report"}
			b := superviseSignal{Session: "s1", Detail: "Second report"}
			if classes[0] != "" {
				a.SourcePermission = testSourcePermission("s1", "report_to_supervisor", json.RawMessage(`{"detail":"first"}`), classes[0])
			}
			if classes[1] != "" {
				b.SourcePermission = testSourcePermission("s1", "report_to_supervisor", json.RawMessage(`{"detail":"second"}`), classes[1])
			}
			joined := joinReports(a, b)
			if joined.Detail != "First report\n—\nSecond report" || joined.SourcePermission != (proto.SourcePermission{}) {
				t.Fatalf("joined report keeps a single call's permission or lost its content: %+v", joined)
			}
		})
	}
}

func TestSourcePermissionMixedDigestFailsClosed(t *testing.T) {
	proof := testSourcePermission("s1", "report_to_supervisor", json.RawMessage(`{}`), "bypass")
	other := proof
	other.Session = "s2"
	for _, tc := range []struct {
		name    string
		signals []superviseSignal
		want    string
	}{
		{"one", []superviseSignal{{Session: "s1", SourcePermission: proof}}, "bypass"},
		{"two same class", []superviseSignal{{Session: "s1", SourcePermission: proof}, {Session: "s2", SourcePermission: other}}, "bypass"},
		{"unknown", []superviseSignal{{Session: "s1", SourcePermission: proof}, {Session: "s2"}}, ""},
		{"empty", nil, ""},
		{"wrong source", []superviseSignal{{Session: "another", SourcePermission: proof}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := devicewire.WithSourcePermission(context.Background(), proof)
			if got := devicewire.SourcePermissionFrom(supervisionSourceContext(ctx, tc.signals)); got.Class != tc.want {
				t.Fatalf("class %+v", got)
			}
		})
	}
	other.Class = "prompting"
	if devicewire.SourcePermissionFrom(supervisionSourceContext(context.Background(), []superviseSignal{{Session: "s1", SourcePermission: proof}, {Session: "s2", SourcePermission: other}})).Valid() {
		t.Fatal("mixed classes attested")
	}
}

func TestNodeProjectionBindsPermissionOnlyToTheOriginalCall(t *testing.T) {
	s, _, _, _ := absorbedPair(t)
	args := json.RawMessage(`{"index":9007199254740993,"text":"a < b"}`)
	for _, original := range []string{"target-chat", "side-chat"} {
		proof := testSourcePermission(original, "agent_send", args, "prompting")
		raw := mustJSON(map[string]any{"session_id": "target-chat", "name": "agent_send", "args": args, "assistant": true,
			"source_permission": proof, "future": json.RawMessage(`{"n":9007199254740993}`)})
		_, handled, err := s.logicalNodeRequest(t.Context(), "connected", "mcp.call", raw,
			func(ctx context.Context, machine, method string, projected json.RawMessage) (any, bool, error) {
				var got struct {
					SessionID  string                  `json:"session_id"`
					Args       json.RawMessage         `json:"args"`
					Future     json.RawMessage         `json:"future"`
					Permission *proto.SourcePermission `json:"source_permission"`
				}
				if err := json.Unmarshal(projected, &got); err != nil {
					t.Fatal(err)
				}
				if machine != "server" || got.SessionID != "side-chat" || string(got.Future) != `{"n":9007199254740993}` ||
					proto.SourceCallDigest("agent_send", got.Args) != proof.Digest {
					t.Fatalf("projected call %s on %s", projected, machine)
				}
				if original == "target-chat" {
					if got.Permission == nil || !got.Permission.Matches(got.SessionID, "agent_send", got.Args) {
						t.Fatalf("lost proof %s", projected)
					}
				} else if got.Permission != nil {
					t.Fatalf("accepted a proof for the wrong physical session %s", projected)
				}
				return nil, true, nil
			})
		if !handled || err != nil {
			t.Fatalf("projection %t %v", handled, err)
		}
	}
}

func TestNodeProjectionPreservesCardAndRequestExtensions(t *testing.T) {
	s, _, _, _ := absorbedPair(t)
	for _, tc := range []struct{ method, raw string }{
		{"interaction.create", `{"interaction":{"id":"card","session_id":"target-chat","kind":"question","extra":"kept"},"future":9007199254740993}`},
		{"mcp.tools", `{"session_id":"target-chat","future":9007199254740993}`},
	} {
		var caller logicalAuthenticated
		_, handled, err := s.logicalNodeRequest(t.Context(), "connected", tc.method, json.RawMessage(tc.raw),
			func(ctx context.Context, machine, method string, projected json.RawMessage) (any, bool, error) {
				caller = ctx.Value(logicalAuthenticatedKey{}).(logicalAuthenticated)
				var got struct {
					Session     string `json:"session_id"`
					Interaction struct {
						Machine string `json:"machine_id"`
						Session string `json:"session_id"`
						Extra   string `json:"extra"`
					} `json:"interaction"`
					Future json.RawMessage `json:"future"`
				}
				if err := json.Unmarshal(projected, &got); err != nil {
					t.Fatal(err)
				}
				if machine != "server" || method != tc.method || !caller.Lease.Load() || caller.PhysicalSession != "target-chat" || string(got.Future) != "9007199254740993" {
					t.Fatalf("caller or extension lost in %s", projected)
				}
				if method == "interaction.create" {
					if got.Interaction.Machine != "server" || got.Interaction.Session != "side-chat" || got.Interaction.Extra != "kept" {
						t.Fatalf("projected interaction %s", projected)
					}
				} else if got.Session != "side-chat" {
					t.Fatalf("projected request %s", projected)
				}
				return nil, true, nil
			})
		if !handled || err != nil || caller.Lease == nil || caller.Lease.Load() {
			t.Fatalf("%s handled %t, err %v, lease %v", tc.method, handled, err, caller.Lease)
		}
	}
}
