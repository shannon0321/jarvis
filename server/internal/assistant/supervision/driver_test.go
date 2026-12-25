package supervision

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDriverFirstDeliveryReconcilesNativeReceipt(t *testing.T) {
	cases := []struct {
		name  string
		echo  proto.SessionEchoState
		retry bool
	}{
		{"native prompt recorded", proto.EchoSeen, false},
		{"native prompt absent", proto.EchoKnownUnseen, true},
		{"missing evidence", proto.EchoUnknown, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var methods []string
			refused := errors.New("the sender did not get a receipt")
			driver := DeviceDriver{Call: func(_ context.Context, method string, params, reply any) error {
				methods = append(methods, method)
				switch method {
				case assistantwire.DeviceSessionSendOnce:
					return refused
				case proto.MethodSessionEchoStatus:
					if got := params.(proto.SessionEchoParams); got.SessionID != "native" || got.ClientMsgID != "intent" {
						t.Fatalf("receipt probe changed target: %+v", got)
					}
					reply.(*proto.SessionEchoStatus).State = tc.echo
				case proto.MethodSessionSendUnseen:
					if params.(map[string]any)["client_msg_id"] != "intent" {
						t.Fatal("recovery changed the delivery ID")
					}
				default:
					t.Fatalf("unexpected call %s", method)
				}
				return nil
			}}
			err := DeliverWithReceipt(t.Context(), driver, assistantwire.DeviceSessionSendOnce, map[string]any{"session_id": "native", "client_msg_id": "intent"})
			if tc.echo == proto.EchoUnknown && err != refused || tc.echo != proto.EchoUnknown && err != nil {
				t.Fatalf("reconciled delivery error = %v", err)
			}
			want := []string{assistantwire.DeviceSessionSendOnce, proto.MethodSessionEchoStatus}
			if tc.retry {
				want = append(want, proto.MethodSessionSendUnseen)
			}
			if !slices.Equal(methods, want) {
				t.Fatalf("delivery attempted %v, want %v", methods, want)
			}
		})
	}
}
