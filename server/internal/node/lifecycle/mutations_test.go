package lifecycle

import (
	"encoding/json"
	"testing"
	"testing/synctest"
)

func TestANewStartIsNotedUntilItIsAnsweredAndHoldsUpNothing(t *testing.T) {
	var gate Mutations
	admit := func(method, raw string) func() {
		t.Helper()
		done, err := gate.Admit(t.Context(), method, json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	first := admit("session.start", `{"session_id":"new-id"}`)
	second := admit("session.start.backend_workspace", `{"session_id":"new-id"}`)
	admit("session.close", `{"session_id":"new-id"}`)()
	if !gate.Starting("new-id") || gate.Starting("other-id") {
		t.Fatal("the start is not noted under its own ID alone")
	}
	first()
	if !gate.Starting("new-id") {
		t.Fatal("one answer ended both starts")
	}
	second()
	resume := admit("session.start", `{"session_id":"new-id","resume_session_id":"public-id"}`)
	if gate.Starting("new-id") || gate.Starting("public-id") {
		t.Fatal("a resume or an answered start passes for a new one")
	}
	resume()
	if admit("session.start", `{}`) != nil || len(gate.starting)+len(gate.tail) != 0 {
		t.Fatalf("left behind: %v, %v", gate.starting, gate.tail)
	}
}

func TestMutationAdmissionOrdersAResumeAndACloseOfTheSameSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var gate Mutations
		resume, err := gate.Admit(t.Context(), "session.start", json.RawMessage(`{"resume_session_id":"public-id"}`))
		if err != nil || resume == nil {
			t.Fatalf("resume admission: %v", err)
		}
		closeAdmitted := make(chan struct{})
		go func() {
			closeSession, err := gate.Admit(t.Context(), "session.close", json.RawMessage(`{"session_id":"public-id"}`))
			if err != nil || closeSession == nil {
				t.Errorf("close admission: %v", err)
				return
			}
			close(closeAdmitted)
			closeSession()
		}()
		synctest.Wait()
		select {
		case <-closeAdmitted:
			t.Fatal("close bypassed the recovery lease")
		default:
		}
		resume()
		<-closeAdmitted
	})
}
