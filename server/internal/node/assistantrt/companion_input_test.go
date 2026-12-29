package assistantrt

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesswire"
)

func TestDeliverCompanionUsesPriorityBudgetAndPreservesReceipts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, test := range []struct {
			priority bool
			want     time.Duration
			response string
			receipt  harnesswire.SendReceipt
		}{
			{true, 3 * time.Second, `{"accepted":true,"queued":true}`, harnesswire.SendReceipt{Accepted: true, Queued: true}},
			{false, 5 * time.Second, `{"accepted":"true","queued":false}`, harnesswire.SendReceipt{}},
		} {
			input := CompanionInput{ID: "thread", Priority: test.priority, ClientMsgID: "message"}
			got, err := DeliverCompanion(context.Background(), 5*time.Second, input, func(ctx context.Context, got CompanionInput) (json.RawMessage, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) != test.want {
					t.Fatalf("deadline = %v, want %v from now", deadline, test.want)
				}
				if got.ID != input.ID || got.ClientMsgID != input.ClientMsgID {
					t.Fatalf("input identity changed: %+v", got)
				}
				return json.RawMessage(test.response), nil
			})
			if err != nil || got != test.receipt {
				t.Fatalf("receipt = %+v, error = %v, want %+v", got, err, test.receipt)
			}
		}
	})
}
