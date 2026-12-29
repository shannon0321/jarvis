package taskleader

import (
	"encoding/json"
	"strings"
	"testing"
)

// The same route table applies to each supervised to-do.
func TestEverySignalKindOfASupervisedTodoHasItsRoute(t *testing.T) {
	t.Parallel()
	want := map[string]Destination{
		KindWorkerStopped: ToSupervisor, KindWorkerFault: ToSupervisor, KindWorkerInput: ToSupervisor,
		KindCheckDue: ToSupervisor, KindParentCloseout: ToSupervisor, KindTodoReady: ToMain, KindAccepted: ToMain, KindMainCloseout: ToMain, KindMainReviewed: ToSupervisor, KindDeliveryUpdate: ToMain,
	}
	for _, kind := range Kinds {
		if got := Route(kind, "", ""); got != want[kind] {
			t.Errorf("%s goes to %s, want %s", kind, got, want[kind])
		}
	}
	if got := Route(KindWorkerInput, ReportProgress, ""); got != Absorbed {
		t.Fatal("progress must remain silent")
	}
	for fault, want := range map[string]Destination{FaultStartFailed: ToMain, FaultStartUnknown: ToMain, "turn_error": ToSupervisor, "worker_offline": ToSupervisor} {
		if got := Route(KindWorkerFault, "", fault); got != want {
			t.Errorf("a %s goes to %s, want %s", fault, got, want)
		}
	}
}

func TestBatchImmediateSeparatesUrgentSignalsFromRoutineCheckDue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind, report string
		want         bool
	}{
		{KindWorkerInput, "", true},
		{KindWorkerInput, "question", true},
		{KindWorkerInput, "blocked", true},
		{KindWorkerInput, ReportProgress, false},
		{KindWorkerFault, "", true},
		{KindMainCloseout, "", true},
		{KindMainReviewed, "", true},
		{KindParentCloseout, "", true},
		{KindTodoReady, "", true},
		{KindAccepted, "", true},
		{KindCheckDue, "", false},
		{KindWorkerStopped, "", false},
	} {
		if got := BatchImmediate(tc.kind, tc.report); got != tc.want {
			t.Errorf("BatchImmediate(%q, %q) = %v, want %v", tc.kind, tc.report, got, tc.want)
		}
	}
}

func TestTheSupervisorsToolsTakeOnlyTheirOwnFields(t *testing.T) {
	t.Parallel()
	if a, err := DecodeRead(json.RawMessage(`{"todo_id":" todo_1 ","turns":3,"full":true,"mode":"final_reply"}`)); err != nil ||
		a.TodoID != "todo_1" || a.Turns != 3 || !a.Full || a.Mode != "final_reply" {
		t.Fatalf("read: %+v %v", a, err)
	}
	if a, err := DecodeRead(json.RawMessage(`{"todo_id":"todo_1","turns":25}`)); err != nil || a.Turns != 10 {
		t.Fatalf("turns > 10 should clamp to 10: %+v, %v", a, err)
	}
	for _, bad := range []string{`{"machine":"box","session_id":"s1"}`, `{"todo_id":"t","conversation":"c"}`, `{"todo_id":""}`,
		`{"todo_id":"t","turns":-1}`, `{"todo_id":"t","mode":"bogus"}`, `{"todo_id":"t"} {}`} {
		if _, err := DecodeRead(json.RawMessage(bad)); err == nil {
			t.Errorf("read took %s", bad)
		}
	}
	if a, err := DecodeSend(json.RawMessage(`{"todo_id":"todo_1","text":" continue "}`)); err != nil || a.Text != "continue" {
		t.Fatalf("send: %+v %v", a, err)
	}
	for _, bad := range []string{`{"todo_id":"t","text":"x","task":{"title":"new work"}}`, `{"todo_id":"t","text":""}`,
		`{"text":"x"}`, `{"todo_id":"t","text":"` + strings.Repeat("x", SendMax+1) + `"}`} {
		if _, err := DecodeSend(json.RawMessage(bad)); err == nil {
			t.Errorf("send took %.80s", bad)
		}
	}
}
