package decisions

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// EndWithTodo withdraws open decision r because its to-do closed at at, and reports whether it did: whatever the owner
// answered now would be dropped (prepareResume). A question the main conversation asked for itself stays, since its
// answer goes back there.
func EndWithTodo(r *managerstore.ExternalDecision, at time.Time) bool {
	if closed(r.State) || r.Source == InternalSource && strings.HasPrefix(r.DedupeKey, mainRequestKeyPrefix) {
		return false
	}
	r.State, r.WithdrawResolution, r.ClosedAt, r.UpdatedAt = StateWithdrawn, WithdrawObsolete, &at, at
	if r.DispatchStatus == deliveryPending {
		r.DispatchStatus = deliverySkipped
	}
	return true
}
