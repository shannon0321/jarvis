package harnesswire

import "testing"

func TestSendReceiptKeepsOnlyExplicitRuntimeEvidence(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]SendReceipt{
		`{"queued":true,"extra":1e400}`: {Queued: true},
		"":                              {},
		`{"ok":true}`:                   {},
		`{"accepted":true,`:             {},
		`{"accepted":"true","queued":true,"extra":42}`:                {Queued: true},
		`{"accepted":true,"queued":true}`:                             {Accepted: true, Queued: true},
		`{"accepted":true,"delivered":"sent"}`:                        {Accepted: true, Sent: true},
		`{"delivered":"sent"}`:                                        {Sent: true},
		`{"delivered":"unknown","input_receipt":{"state":"visible"}}`: {},
	} {
		if got := ReadSendReceipt([]byte(raw)); got != want {
			t.Errorf("receipt for %q = %+v, want %+v", raw, got, want)
		}
	}
}
