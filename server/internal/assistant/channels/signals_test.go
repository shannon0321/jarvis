package channels

import (
	"testing"
	"time"
)

func TestSignalDescriptorsKeepPersistedKeysAndDeliveryRules(t *testing.T) {
	t.Parallel()
	r := NewSignalRegistry()
	for _, tc := range []struct {
		signal        Signal
		key, level    string
		urgent, quick bool
	}{
		{Signal{Kind: "worker_stopped"}, "todo|worker_stopped", Triage, false, false},
		{Signal{Kind: "worker_fault"}, "todo|worker_fault", Triage, true, true},
		{Signal{Kind: "worker_fault", SupervisorUp: true}, "todo|worker_fault@origin", Triage, true, true},
		{Signal{Kind: "worker_input", Report: "blocked"}, "todo|worker_input:blocked", Triage, true, true},
		{Signal{Kind: "worker_input", Report: "question", SupervisorUp: true}, "todo|worker_input:question@origin", Triage, true, true},
		{Signal{Kind: "worker_input", Key: "interaction"}, "todo|worker_input@interaction", Triage, true, true},
		{Signal{Kind: "check_due"}, "todo|check_due", Triage, false, false},
		{Signal{Kind: "todo_ready"}, "todo|todo_ready", Triage, true, true},
		{Signal{Kind: "main_reviewed", Key: "piece@7"}, "todo|main_reviewed@piece@7", Triage, true, true},
		{Signal{Kind: "future"}, "todo|future", Triage, false, false},
	} {
		s := tc.signal
		s.Todo = "todo"
		d := r.Describe(s)
		if key := d.TaskKey(s); key != tc.key || d.Level != tc.level || d.Urgent != tc.urgent || d.Immediate != tc.quick {
			t.Errorf("%+v: key=%q level=%q urgent=%v immediate=%v", s, key, d.Level, d.Urgent, d.Immediate)
		}
	}
}

func TestImmediateSignalsKeepTheirExplicitNotBefore(t *testing.T) {
	t.Parallel()
	r := NewSignalRegistry()
	at := time.Unix(100, 0)
	notBefore := at.Add(3 * time.Minute)
	batchUntil := at.Add(time.Hour)
	d := r.Describe(Signal{Kind: "worker_fault"})
	if got := d.DueAt(at, notBefore, batchUntil, 15*time.Second); !got.Equal(notBefore) {
		t.Fatalf("due at %s, want %s", got, notBefore)
	}
}

func TestRoutineSignalsWaitOnlyForTheirOwnRecipientHold(t *testing.T) {
	t.Parallel()
	r := NewSignalRegistry()
	at := time.Unix(100, 0)
	d := r.Describe(Signal{Kind: "worker_stopped"})
	if got := d.DueAt(at, time.Time{}, time.Time{}, 3*time.Second); !got.Equal(at.Add(3 * time.Second)) {
		t.Fatalf("unheld routine signal due at %s, want its gather", got)
	}
	hold := at.Add(10 * time.Minute)
	if got := d.DueAt(at, time.Time{}, hold, 3*time.Second); !got.Equal(hold) {
		t.Fatalf("held routine signal due at %s, want its recipient's hold %s", got, hold)
	}
	if got := r.Describe(Signal{Kind: "accepted"}).DueAt(at, time.Time{}, hold, 3*time.Second); !got.Equal(at.Add(3 * time.Second)) {
		t.Fatalf("an immediate signal waited for a recipient hold: %s", got)
	}
	check := r.Describe(Signal{Kind: "check_due"})
	if got := check.DueAt(at, time.Time{}, time.Time{}, 15*time.Second); !got.Equal(at.Add(15 * time.Second)) {
		t.Fatalf("unheld check_due due at %s, want its gather window", got)
	}
	if got := check.DueAt(at, time.Time{}, hold, 15*time.Second); !got.Equal(hold) {
		t.Fatalf("held check_due due at %s, want its recipient hold %s", got, hold)
	}
	for _, urgent := range []string{"worker_input", "worker_fault", "ready_for_main_closeout", "main_reviewed"} {
		if got := r.Describe(Signal{Kind: urgent}).DueAt(at, time.Time{}, hold, 15*time.Second); !got.Equal(at) {
			t.Fatalf("urgent %s waited instead of firing immediately: %s", urgent, got)
		}
	}
}

func TestInboxSignalsUseTheInboxEnvelope(t *testing.T) {
	t.Parallel()
	PublishSignal(Signal{Kind: "inbox"}, "payload", func(envelope SignalEnvelope[string]) {
		if _, ok := envelope.(Inbox[string]); !ok || envelope.Body() != "payload" {
			t.Errorf("received %+v", envelope)
		}
	})
}
