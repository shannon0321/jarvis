package conversation

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	RelayLookGap   = 10 * time.Second
	RelayLookLimit = 3
)

// QueuedDelivery is one reserved head. The Manager compares and persists its exact generation.
type QueuedDelivery interface {
	ReserveAttempt(triedAt time.Time) (reserved bool, err error)
	SendAttempt(context.Context) (inDoubt bool, err error)
	LookForAttempt() bool
	RememberDoubt(context.Context)
}

// TryQueuedRelay checkpoints the attempt before sending and reconciles an ambiguous result before scheduling a retry.
func (d *Domain) TryQueuedRelay(ctx context.Context, to string, triedAt time.Time, retryGap time.Duration, delivery QueuedDelivery) (time.Duration, error) {
	if triedAt.IsZero() {
		triedAt = d.now().UTC()
	} else {
		d.logf("relay to %s: no match after %d transcript checks; trying again", textfmt.Short(to), RelayLookLimit)
	}
	reserved, err := delivery.ReserveAttempt(triedAt)
	if !reserved || err != nil {
		return retryGap, err
	}
	inDoubt, err := delivery.SendAttempt(ctx)
	if !inDoubt {
		return 0, err
	}
	if delivery.LookForAttempt() {
		return 0, nil
	}
	delivery.RememberDoubt(ctx)
	return RelayLookGap, nil
}

func (d *Domain) NextRelayLook(looks int) (int, time.Time) {
	return min(looks+1, RelayLookLimit), d.now().UTC().Add(RelayLookGap)
}
