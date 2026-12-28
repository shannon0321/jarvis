package devices

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devices/inputdelivery"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/keylock"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestSourcePermissionCannotBeClaimedThroughParams(t *testing.T) {
	proof := proto.SourcePermission{At: time.Now(), Session: "sender", Generation: "generation", Class: "bypass", Digest: strings.Repeat("a", 64)}
	for _, raw := range []string{
		`{"source_permission":{"class":"bypass"},"SOURCE_PERMISSION":{},"From_Mode":"bypass","text":"hi"}`,
		`{"source_permission":{},"source_permission":{"class":"bypass"},"text":"hi"}`,
		`{"source\u005fpermission":{},"FROM_MODE":"bypass","text":"hi"}`,
	} {
		for _, supported := range []bool{false, true} {
			for _, trusted := range []bool{false, true} {
				ctx := context.Background()
				if trusted {
					ctx = devicewire.WithSourcePermission(ctx, proof)
				}
				out, source, err := sourcePermissionParams(ctx, json.RawMessage(raw), supported)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]json.RawMessage
				_ = json.Unmarshal(out, &fields)
				n := 0
				for k := range fields {
					if strings.EqualFold(k, "from_mode") {
						t.Errorf("forged class survived: %s", out)
					}
					if strings.EqualFold(k, "source_permission") {
						n++
					}
				}
				want := supported && trusted
				if source != want || (want && n != 1) || (!want && n != 0) || string(fields["text"]) != `"hi"` {
					t.Fatalf("supported=%v trusted=%v: %s", supported, trusted, out)
				}
			}
		}
	}
}

func TestMCPSourceRPCRequiresTheManagerPath(t *testing.T) {
	d := newTestDevices(t)
	node := &testNode{}
	connectedMachine(t, d, "demo", node)
	for _, method := range []string{nodeproto.MCPSourceDiscover, nodeproto.MCPSourceCall, nodeproto.MCPSourceStop, nodeproto.AndroidStatus} {
		_, err := d.Call(t.Context(), devicewire.NodeCall{MachineID: "demo", Method: method})
		var rpcErr *rpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != "forbidden" || len(node.seen(method)) != 0 {
			t.Fatalf("relayed caller reached %s: %v", method, err)
		}
	}
}

func TestSourcePermissionUsesReservedDeliveryOnlyForNewNodes(t *testing.T) {
	d := newTestDevices(t)
	modern := &testNode{info: &proto.NodeInfo{Protocol: nodeproto.Version, Capabilities: nodeproto.Announced}}
	old := &testNode{}
	connectedMachine(t, d, "modern", modern)
	connectedMachine(t, d, "old", old)
	calls := modern.seen("node.info")
	var hello nodeproto.NodeInfoQuery
	if len(calls) == 0 || json.Unmarshal([]byte(strings.TrimPrefix(calls[0], "node.info ")), &hello) != nil ||
		!slices.Contains(hello.ManagerFeatures, nodeproto.SourcePermissions) || !slices.Contains(hello.ManagerFeatures, proto.FeatureSessionStream) {
		t.Fatalf("initial capability announcement: %v", calls)
	}
	proof := proto.SourcePermission{At: time.Now(), Session: "sender", Generation: "generation", Class: "bypass", Digest: strings.Repeat("a", 64)}
	ctx := devicewire.WithSourcePermission(context.Background(), proof)
	raw := json.RawMessage(`{"session_id":"target","text":"hi","SOURCE_PERMISSION":{},"from_mode":"bypass","OWNER_INPUT":true}`)
	for _, id := range []string{"modern", "old"} {
		if _, err := d.CallNode(ctx, id, "session.send", raw); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Call(context.Background(), devicewire.NodeCall{MachineID: id, Method: nodeproto.SourceSend, Params: raw}); err != inputdelivery.ErrReservedOwnerControl {
			t.Fatalf("caller reached reserved path: %v", err)
		}
		if _, err := d.CallNode(ctx, id, nodeproto.SourceSend, raw); err != inputdelivery.ErrReservedOwnerControl {
			t.Fatalf("raw internal method accepted: %v", err)
		}
	}
	got := modern.seen(nodeproto.SourceSend)
	if len(got) != 1 || !strings.Contains(got[0], `"source_permission"`) || strings.Contains(strings.ToLower(got[0]), "owner_input") {
		t.Fatalf("modern: %v", got)
	}
	got = old.seen("session.send")
	if len(got) != 1 || strings.Contains(strings.ToLower(got[0]), "source_permission") || strings.Contains(strings.ToLower(got[0]), "from_mode") {
		t.Fatalf("legacy: %v", got)
	}
}

func TestAgentInputAdmissionRunsAtEveryNativeDelivery(t *testing.T) {
	d := newTestDevices(t)
	n := &testNode{}
	var prepared, released []string
	d.opts.AdmitAgentInput = func(_ context.Context, machine, method string, raw json.RawMessage) (func(context.Context) error, func(), error) {
		if method != "session.send" && method != "session.start" && method != proto.MethodSessionSendUnseen {
			return nil, nil, nil
		}
		if machine != "box" || !strings.Contains(string(raw), "target") {
			t.Errorf("unexpected input target: %s, %s", machine, raw)
		}
		before := len(n.seen(method))
		return func(context.Context) error {
				prepared = append(prepared, method)
				return nil
			}, func() {
				if len(n.seen(method)) != before+1 {
					t.Errorf("%s: released admission before native delivery", method)
				}
				released = append(released, method)
			}, nil
	}
	connectedMachine(t, d, "box", n)
	p := heldSend("box", "target", "owner-input", "Follow up")
	if _, err := d.Call(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	p.Caller.CredentialID = ""
	queued, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if outcome, why := d.heldDeliver(t.Context(), queued, "en", false); outcome != heldDelivered {
		t.Fatalf("held delivery: outcome=%v, %s", outcome, why)
	}
	if _, err := d.CallNode(t.Context(), "box", "session.start", json.RawMessage(`{"resume_session_id":"target"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CallNode(t.Context(), "box", proto.MethodSessionSendUnseen, json.RawMessage(`{"session_id":"target","text":"Retry"}`)); err != nil {
		t.Fatal(err)
	}
	want := []string{"session.send", "session.send", "session.start", proto.MethodSessionSendUnseen}
	if !slices.Equal(prepared, want) || !slices.Equal(released, want) {
		t.Fatalf("native deliveries were not admitted and released in order: %v / %v", prepared, released)
	}
}

func TestDeviceCallBudgetIncludesWaitingForAgentInputAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newTestDevices(t)
		offlineMachine(d, "box", "Box")
		var locks keylock.Map[string]
		release := locks.Lock("target")
		defer release()
		d.opts.AdmitAgentInput = func(ctx context.Context, _, _ string, _ json.RawMessage) (func(context.Context) error, func(), error) {
			unlock, err := locks.LockContext(ctx, "target")
			return func(context.Context) error { return nil }, unlock, err
		}
		// Ordinary Hub RPCs carry the budget in the envelope, without a caller deadline.
		_, err := d.callNode(context.Background(), devicewire.NodeCall{
			MachineID: "box",
			Method:    "session.send",
			TimeoutMS: 20,
			Params:    json.RawMessage(`{"session_id":"target","text":"Follow up"}`),
		})
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, rpc.ErrNotSent) {
			t.Fatalf("the request's deadline did not bound admission: %v", err)
		}
	})
}
