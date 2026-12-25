package devices

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A store that does not answer an owner's Retry or Delete of a held message is the same 503 with held_unavailable on
// the devices' route and on the manager's route for a logical row (HeldRetry/HeldDelete's error through apierr.Call),
// so an app sees one answer whichever route served its session.
func TestHeldRoutesAnswerAStoreFailureAlike(t *testing.T) {
	d := newTestDevices(t)
	m := offlineMachine(d, "mac", "Studio Mac")
	storeDown := errors.New("the store did not answer")
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/sessions/mac/s1/held/m1", nil)
	r.Header.Set(assistantwire.RoleHeader, "full")
	r.Header.Set(assistantwire.PersonHeader, "1")
	devices := httptest.NewRecorder()
	d.heldRoute(devices, r, m, func(context.Context, string, string, string) (bool, error) { return true, storeDown })

	manager := httptest.NewRecorder()
	apierr.Call(manager, heldRPCError(context.Background(), storeDown))

	for name, rec := range map[string]*httptest.ResponseRecorder{"devices": devices, "manager": manager} {
		var body struct {
			Code string `json:"code"`
		}
		if rec.Code != http.StatusServiceUnavailable || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Code != proto.CodeHeldUnavailable {
			t.Errorf("%s route: %d %s, want 503 %s", name, rec.Code, rec.Body, proto.CodeHeldUnavailable)
		}
	}

	// A message being sent stays a conflict on both.
	conflict := httptest.NewRecorder()
	apierr.Call(conflict, heldRPCError(context.Background(), errHeldSendingNow))
	if conflict.Code != http.StatusConflict {
		t.Errorf("sending now: %d %s", conflict.Code, conflict.Body)
	}
}
