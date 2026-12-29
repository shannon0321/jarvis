package agents

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type idleDeliveryStore struct {
	Store
	claims atomic.Int32
	next   time.Time
}

func (st *idleDeliveryStore) A2ANextCheck(context.Context) (time.Time, error) { return st.next, nil }
func (st *idleDeliveryStore) A2AClaim(context.Context, int) ([]managerstore.A2ARow, error) {
	st.claims.Add(1)
	return nil, nil
}

func TestIdleDeliverySleepsUntilTheNextDeadlineOrWake(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st := &idleDeliveryStore{}
		s := New(Dependencies{Store: func() Store { return st }, Visibility: &a2aTestHub{}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.RunDelivery(ctx)
		synctest.Wait()
		time.Sleep(time.Minute)
		synctest.Wait()
		if st.claims.Load() != 8 {
			t.Fatalf("empty minute: %d claims", st.claims.Load())
		}
		st.next = time.Now().Add(3 * time.Second)
		s.Wake()
		synctest.Wait()
		if st.claims.Load() != 9 {
			t.Fatal("new work did not wake the worker")
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if st.claims.Load() != 10 {
			t.Fatal("missed earliest retry")
		}
	})
}
