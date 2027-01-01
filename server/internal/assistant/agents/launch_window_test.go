package agents

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type pausedLaunchStore struct {
	Store
	resume chan struct{}
}

func (p pausedLaunchStore) A2ACreate(ctx context.Context, row managerstore.A2ARow) (*managerstore.A2ARow, error) {
	<-p.resume
	return p.Store.A2ACreate(ctx, row)
}

func TestConcurrentPeerRetryAcrossWindows(t *testing.T) {
	t.Parallel()
	s, h, st, cfg, from, _ := a2aFixture(t)
	synctest.Test(t, func(t *testing.T) {
		hold := pausedLaunchStore{st, make(chan struct{})}
		raw := []byte(`{"prompt":"Review the build."}`)
		h.clock.now = time.Now().Truncate(a2aRetryWindow).Add(-time.Second)
		var ids [2]string
		create := func(i int, store Store) {
			m, err := s.a2aCreate(t.Context(), store, cfg, from, raw)
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = m.ID
		}
		go create(0, hold)
		synctest.Wait()
		h.clock.now = h.clock.now.Add(time.Second)
		go create(1, st)
		synctest.Wait()
		other, err := s.a2aCreate(t.Context(), st, cfg, from, []byte(`{"prompt":"Review the tests."}`))
		close(hold.resume)
		synctest.Wait()
		if err != nil || ids[0] == "" || ids[0] != ids[1] || other.ID == ids[0] {
			t.Fatalf("retry receipts=%v independent receipt=%+v err=%v", ids, other, err)
		}
		t.Logf("receipt IDs %v", ids)
	})
}
