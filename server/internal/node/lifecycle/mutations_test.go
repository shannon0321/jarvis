package lifecycle

import (
	"encoding/json"
	"testing"
	"testing/synctest"
)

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
