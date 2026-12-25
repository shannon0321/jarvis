package supervision

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"
)

type digestLedgerFixture struct {
	fingerprints map[string]Fingerprint
	pending      map[string]PendingDelivery
}

func (f *digestLedgerFixture) ReadFingerprints(_ context.Context, out *map[string]Fingerprint) (bool, error) {
	*out = maps.Clone(f.fingerprints)
	return true, nil
}

func (f *digestLedgerFixture) SaveFingerprints(_ context.Context, fingerprints map[string]Fingerprint) error {
	f.fingerprints = maps.Clone(fingerprints)
	return nil
}

func (f *digestLedgerFixture) PendingDeliveries(context.Context) (map[string]PendingDelivery, error) {
	return f.pending, nil
}

func (*digestLedgerFixture) TodoClosedAt(string) (*time.Time, bool, bool) { return nil, true, true }
func (*digestLedgerFixture) Assigned(string) bool                         { return true }

func TestDigestReservationRecoversPendingAndSuppressesConfirmed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	a := DeliverySignal{ID: "slot-a", Signal: &Signal{Todo: "task-a", Kind: "todo_ready", Key: "occurrence-a"}}
	b := DeliverySignal{ID: "slot-b", Signal: &Signal{Todo: "task-b", Kind: "todo_ready", Key: "occurrence-b"}}
	ledger := &digestLedgerFixture{pending: map[string]PendingDelivery{a.ID: {Key: a.Key}}}
	deps := Dependencies{Ledger: ledger, Logf: t.Logf}
	domain := New(deps)
	ctx := t.Context()
	receipt := Receipt(*a.Signal, "supervisor", 3)
	ctx = WithDelivery(ctx, map[string][]DeliveryReceipt{a.Todo: {receipt}})
	if admitted, _, err := domain.ReserveDigest(ctx, []DeliverySignal{a, b}, now, ConversationDelivery); err != nil ||
		!slices.Equal(admitted, []int{0, 1}) {
		t.Fatalf("initial delivery selected %v, %v", admitted, err)
	}
	domain.ConfirmDigest(ctx, []DeliverySignal{b}, nil)

	restarted := New(deps)
	if admitted, _, err := restarted.ReserveDigest(ctx, []DeliverySignal{b, a}, now, ConversationDelivery); err != nil ||
		!slices.Equal(admitted, []int{1}) {
		t.Fatalf("recovery selected %v, %v", admitted, err)
	}
	key, _ := FingerprintKey(*a.Signal)
	if got := ledger.fingerprints[key].Delivery; got == nil || *got != receipt {
		t.Fatalf("recovered reservation receipt = %+v, want %+v", got, receipt)
	}
}

func TestDigestResumeClaimIsReleasedWithoutDurableAcknowledgement(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	g := DeliverySignal{ID: "slot", Signal: &Signal{Todo: "task", Kind: "todo_ready", Key: "occurrence"}}
	ledger := &digestLedgerFixture{}
	domain := New(Dependencies{Ledger: ledger, Logf: t.Logf})
	reserve := func() ([]int, func()) {
		t.Helper()
		admitted, release, err := domain.ReserveDigest(t.Context(), []DeliverySignal{g}, now, LeaderDelivery)
		if err != nil {
			t.Fatal(err)
		}
		return admitted, release
	}
	if admitted, release := reserve(); !slices.Equal(admitted, []int{0}) || !domain.DigestInFlight(*g.Signal) {
		t.Fatalf("initial resume selected %v", admitted)
	} else {
		if duplicates, _ := reserve(); len(duplicates) != 0 {
			t.Fatalf("accepted another resume while in flight: %v", duplicates)
		}
		release()
	}
	if admitted, release := reserve(); !slices.Equal(admitted, []int{0}) || len(ledger.fingerprints) != 0 {
		t.Fatalf("retry selected %v with durable fingerprints %+v", admitted, ledger.fingerprints)
	} else {
		release()
	}
}
