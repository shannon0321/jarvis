package harnesswire

import (
	"slices"
	"testing"
)

// The codes a relay keeps for later are the ones the adapter contract holds or retries, the same list the relay book
// used before it was declared here; any other code reaches its sender.
func TestSendRefusalsHoldOrRetryTheWaitingCodes(t *testing.T) {
	want := []string{"adapter_busy", "adapter_revision_mismatch", "adapter_timeout", "adapter_unavailable",
		"assistant_control_failed", "busy", "compacting", "deadline", "handover", "interaction_pending", "node_restarting",
		"runtime_away"}
	if got := WaitingRefusals(); !slices.Equal(got, want) {
		t.Fatalf("waiting refusals %v, want %v", got, want)
	}
	for code, action := range map[string]SendRefusal{"interaction_pending": HoldSend, "busy": HoldSend, "compacting": HoldSend,
		"handover": RetrySend, "node_restarting": RetrySend, "app_server_rejected": FailSend, "": FailSend} {
		if got := SendRefusalOf(code); got != action {
			t.Errorf("%q: %q, want %q", code, got, action)
		}
	}
}
