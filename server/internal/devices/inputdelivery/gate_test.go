package inputdelivery

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

func TestHeldInputUsesTheNodesMessageID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		fields, want string
	}{
		{`"CLIENT_MSG_ID":"existing"`, "existing"},
		{`"client_msg_id":"first","Client_Msg_Id":"last"`, "last"},
		{`"CLIENT_MSG_ID":""`, ""},
		{`"client_msg_id":null`, ""},
		{`"client_msg_id":42`, ""},
		{`"other":"client_msg_id"`, ""},
	} {
		p := devicewire.NodeCall{Method: proto.MethodSessionSteer, Params: json.RawMessage(
			`{"session_id":"s","extra":{"first":9007199254740993},"extra":{"second":true},` + tc.fields + `}`)}
		var held int
		queue := Queue{Hold: func(_ context.Context, call devicewire.NodeCall, session, id string) error {
			held++
			var got struct {
				proto.SessionEchoParams
				Extra struct {
					First  int64
					Second bool
				}
			}
			if err := json.Unmarshal(call.Params, &got); err != nil {
				t.Fatal(err)
			}
			if call.Method != "session.send" || session != "s" || got.ClientMsgID != id ||
				(tc.want == "" && !strings.HasPrefix(id, "held-input-")) || (tc.want != "" && (id != tc.want || string(call.Params) != string(p.Params))) ||
				got.Extra.First != 9007199254740993 || !got.Extra.Second {
				t.Errorf("input %s queued as %q with %s", tc.fields, id, call.Params)
			}
			return nil
		}}
		var g Gate
		_, err := g.Deliver(t.Context(), p, false, func(string) bool { return true }, queue, func() (json.RawMessage, error) {
			t.Fatal("blocked input reached the transport")
			return nil, nil
		})
		if held != 1 || !PendingRefusal(err) {
			t.Fatalf("held = %d, err = %v", held, err)
		}
	}
}

func TestDirectOwnerRequiresExplicitRefusalAndStorageReceipt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, code, data string
		hold             bool
	}{
		{"nothing delivered", proto.CodeInteractionPending, `{"delivered":"none"}`, true},
		{"unknown", proto.CodeInteractionPending, `{"delivered":"unknown"}`, false},
		{"no evidence", proto.CodeInteractionPending, `{}`, false},
		{"other refusal", "failed_precondition", `{"delivered":"none"}`, false},
		{"busy", assistantwire.CodeConversationBusy, `{"delivered":"none"}`, true},
		{"busy unknown", assistantwire.CodeConversationBusy, `{"delivered":"unknown"}`, false},
		{"busy without receipt", assistantwire.CodeConversationBusy, `{}`, false},
		{"offline", devicewire.CodeMachineOffline, `{"delivered":"none"}`, false},
		{"dialog", screen.DialogOpen, `{"delivered":"none"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := devicewire.NodeCall{MachineID: "box", Method: "session.send", Params: json.RawMessage(`{"session_id":"s","client_msg_id":"one"}`),
				Caller: &devicewire.Caller{Kind: "device"}, Submission: &devicewire.Submission{ID: "submit", Kind: "human_input"}, InteractionHold: &devicewire.Hold{}}
			refusal := &rpc.Error{Code: tc.code, Data: json.RawMessage(tc.data)}
			var holds, sends int
			queue := Queue{
				Behind: func(context.Context, devicewire.NodeCall, string, string) error { return nil },
				Hold:   func(context.Context, devicewire.NodeCall, string, string) error { holds++; return nil },
			}
			var g Gate
			_, err := g.Deliver(t.Context(), p, false, func(string) bool { return true }, queue, func() (json.RawMessage, error) { sends++; return nil, refusal })
			if err != refusal || (holds == 1) != tc.hold || sends != 1 {
				t.Fatalf("err=%v holds=%d sends=%d", err, holds, sends)
			}
		})
	}
}

func TestInterruptReachesControlPathDuringInteraction(t *testing.T) {
	t.Parallel()
	p := devicewire.NodeCall{MachineID: "box", Method: "session.interrupt",
		Params: json.RawMessage(`{"session_id":"worker","cancel_queued":true}`)}
	var gate Gate
	called := false
	_, err := gate.Deliver(t.Context(), p, false, func(string) bool { return true }, Queue{}, func() (json.RawMessage, error) {
		called = true
		return json.RawMessage(`{"settled":true}`), nil
	})
	if !called || err != nil {
		t.Fatalf("interrupt reached node = %v, error = %v", called, err)
	}
}
