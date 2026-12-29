package assistant

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// trackRegistryStore is a memStore with a registry (assistant_tracks) of its own.
type trackRegistryStore struct {
	*memStore
	rows []managerstore.Track
}

func (st *trackRegistryStore) Tracks(context.Context) ([]managerstore.Track, error) {
	return st.rows, nil
}

// The registry and the policy (#13104): the main space turns nothing on, a sensitive track everything, and a slug the
// registry does not know is as strict as a sensitive track.
func TestTrackPolicy(t *testing.T) {
	ctx := context.Background()
	s := newTestService(t, newFakeHub())
	if got := s.trackPolicy(ctx, ""); got != (TrackPolicy{}) {
		t.Errorf("main = %+v, want all off", got)
	}
	if got := s.trackPolicy(ctx, testSpace); got != strictPolicy {
		t.Errorf("a sensitive track = %+v, want all on", got)
	}
	if got := s.trackPolicy(ctx, "qa-unknown"); got != strictPolicy {
		t.Errorf("an unregistered slug = %+v, want strict", got)
	}
	if !s.trackKnown(ctx, "") || !s.trackKnown(ctx, testSpace) || s.trackKnown(ctx, "qa-unknown") {
		t.Error("trackKnown: want the main space and registered tracks only")
	}
}
