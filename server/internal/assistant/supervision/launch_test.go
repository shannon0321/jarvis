package supervision

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

type bindingRecorder struct {
	stages []string
}

func (r *bindingRecorder) PrepareTaskSession(context.Context, assistantwire.SessionBinding) error {
	return nil
}

func (r *bindingRecorder) PendingTaskSessions(context.Context, int) ([]assistantwire.SessionBinding, error) {
	return nil, nil
}

func (r *bindingRecorder) UpdateTaskSession(_ context.Context, b assistantwire.SessionBinding, previous string) error {
	r.stages = append(r.stages, previous+"->"+b.State)
	return nil
}

func TestSupervisorBindingGatesTheBusinessIntent(t *testing.T) {
	const want = "<persona-context kind=\"conversation-role\">\nReport only observations\n</persona-context>\n\nCheck the first result\n\nAttached: build log"
	orig := map[string]any{
		"prompt":   want,
		"launcher": "agy", "model": "gemini-4-neon-xhigh", "effort": "xhigh",
	}
	binding := PrepareBinding("launch", "todo", "machine", "leader", orig, time.Unix(1000, 0))
	SeparateFirstIntent(orig, binding)
	if orig["prompt"] != "" {
		t.Fatalf("the native start retained input: %+v", orig)
	}
	store := &bindingRecorder{}
	sent := 0
	send := func(_ context.Context, method string, payload map[string]any) error {
		sent++
		if method != assistantwire.DeviceSessionSendOnce || payload["client_msg_id"] != binding.Intent.ID ||
			payload["text"] != want {
			t.Fatalf("unfenced first delivery: %s %v", method, payload)
		}
		return nil
	}
	unready := errors.New("the native catalog is unavailable")
	refuse := func(context.Context, *assistantwire.SessionBinding) error { return unready }
	if err := FirstDelivery(t.Context(), &binding, "native", store, refuse, send); !errors.Is(err, unready) || sent != 0 || len(store.stages) != 0 {
		t.Fatalf("an unready driver received a first intent: %d %v %v", sent, store.stages, err)
	}
	ready := func(_ context.Context, b *assistantwire.SessionBinding) error {
		b.Reachable = "mcp"
		return nil
	}
	if err := FirstDelivery(t.Context(), &binding, "native", store, ready, send); err != nil || sent != 1 {
		t.Fatalf("ready delivery: %d %v", sent, err)
	}
	if !slices.Equal(store.stages, []string{"prepared->ready", "ready->first_input_accepted"}) {
		t.Fatalf("unexpected durable sequence: %v", store.stages)
	}
}
