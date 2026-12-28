package supervision

import (
	"context"
	"maps"
	"slices"
	"time"
)

const dedupWindow = 30 * time.Minute

type DigestDelivery uint8

const (
	ConversationDelivery DigestDelivery = iota
	// LeaderDelivery reserves in memory only, while the supervisor Agent is sent the message: the outbox keeps it until
	// it is confirmed, and only then is it history.
	LeaderDelivery
)

// DeliverySignal binds a signal to the Manager outbox slot it occupied.
type DeliverySignal struct {
	ID string
	*Signal
}

type PendingDelivery struct {
	Key          string
	Predecessors []string
}

// DigestLedger accesses durable fingerprints and pending delivery keys. The
// Manager holds its digest reservation lock from reservation through delivery.
type DigestLedger interface {
	ReadFingerprints(context.Context, *map[string]Fingerprint) (stored bool, err error)
	SaveFingerprints(context.Context, map[string]Fingerprint) error
	PendingDeliveries(context.Context) (map[string]PendingDelivery, error)
	TodoClosedAt(string) (*time.Time, bool, bool)
	Assigned(string) bool
}

type digestReservations struct {
	history  map[string]Fingerprint
	inFlight map[[2]string]struct{}
}

func (d *Domain) DigestInFlight(g Signal) bool {
	key, hash := FingerprintKey(g)
	_, ok := d.reservations.inFlight[[2]string{key, hash}]
	return ok
}

// ReserveDigest returns indices into the input in the same order as the
// rendered entries.
func (d *Domain) ReserveDigest(ctx context.Context, signals []DeliverySignal, now time.Time, delivery DigestDelivery) ([]int, func(), error) {
	b := &d.reservations
	history := b.history
	if _, err := d.ledger.ReadFingerprints(ctx, &history); err != nil {
		return nil, nil, err
	}
	next := maps.Clone(history)
	if next == nil {
		next = make(map[string]Fingerprint)
	}
	PruneFingerprints(next, now, dedupWindow, DedupRetention, d.ledger.TodoClosedAt)
	pending, err := d.ledger.PendingDeliveries(ctx)
	if err != nil {
		return nil, nil, err
	}
	var admitted []int
	var sending [][2]string
	leader := delivery == LeaderDelivery
	for i, g := range signals {
		key, hash := FingerprintKey(*g.Signal)
		receipt := ReceiptFor(ctx, *g.Signal)
		// Only a confirmed delivery to this binding can suppress a distinct occurrence.
		if seen := next[key]; g.QuietKey != "" && seen.Quiet == g.QuietKey && seen.Key == "" &&
			receipt != nil && seen.Delivery != nil && receipt.Binding == seen.Delivery.Binding && receipt.Revision == seen.Delivery.Revision {
			continue
		}
		if seen, ok := next[key]; ok && seen.Hash == hash && (seen.Permanent || seen.Todo != "" || now.Sub(seen.At) < dedupWindow) {
			if seen.Permanent && seen.Key == "" {
				continue
			}
			current, undelivered := pending[g.ID]
			if !undelivered || current.Key != g.Key || seen.Key != g.Key && !slices.Contains(current.Predecessors, seen.Key) {
				continue
			}
		}
		id := [2]string{key, hash}
		if leader {
			if _, flying := b.inFlight[id]; flying {
				continue
			}
			if b.inFlight == nil {
				b.inFlight = make(map[[2]string]struct{})
			}
			b.inFlight[id] = struct{}{}
			sending = append(sending, id)
		}
		fingerprint := Fingerprint{Hash: hash, At: now.UTC(), Key: g.Key, Delivery: receipt, Quiet: g.QuietKey}
		if g.Kind != "worker_input" || g.TaskQuestion() {
			fingerprint.Todo = g.Todo
		}
		next[key] = fingerprint
		admitted = append(admitted, i)
	}
	if leader {
		return admitted, func() {
			for _, id := range sending {
				delete(b.inFlight, id)
			}
		}, nil
	}
	if len(admitted) == 0 {
		return nil, func() {}, nil
	}
	if err := d.ledger.SaveFingerprints(ctx, next); err != nil {
		return nil, nil, err
	}
	b.history = next
	previous := maps.Clone(history)
	if previous == nil {
		previous = make(map[string]Fingerprint)
	}
	return admitted, func() {
		b.history = previous
		call, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := d.ledger.SaveFingerprints(call, previous); err != nil {
			d.logf("supervise: could not release deduplication reservation: %v", err)
		}
	}, nil
}

// ConfirmDigest clears reservation keys only for matching acknowledged
// occurrences. Rendered keys refer to the payload already delivered.
func (d *Domain) ConfirmDigest(ctx context.Context, signals []DeliverySignal, rendered map[[2]string]string) {
	b := &d.reservations
	history := b.history
	if _, err := d.ledger.ReadFingerprints(ctx, &history); err != nil {
		d.logf("supervise: could not read deduplication history for delivery acknowledgment: %v", err)
		return
	}
	next := maps.Clone(history)
	changed := false
	for _, g := range signals {
		stable := ActiveSignal(g.Kind)
		if !stable && !d.ledger.Assigned(g.Todo) {
			continue
		}
		key := rendered[[2]string{g.ID, g.Key}]
		if key == "" {
			if !stable {
				continue
			}
			key, _ = FingerprintKey(*g.Signal)
		}
		if seen, ok := next[key]; ok && seen.Key != "" && seen.Key == g.Key {
			seen.Key = ""
			next[key] = seen
			changed = true
		}
	}
	if !changed {
		return
	}
	if err := d.ledger.SaveFingerprints(ctx, next); err != nil {
		d.logf("supervise: could not persist delivery acknowledgment: %v", err)
	}
	b.history = next
}

func (d *Domain) ReleaseDigest(ctx context.Context, signals []DeliverySignal) error {
	b := &d.reservations
	history := b.history
	if _, err := d.ledger.ReadFingerprints(ctx, &history); err != nil {
		d.logf("supervise: could not read the deduplication history: %v", err)
		return err
	}
	next := maps.Clone(history)
	for _, g := range signals {
		key, _ := FingerprintKey(*g.Signal)
		if seen, ok := next[key]; ok && seen.Hash == g.Key {
			delete(next, key)
		}
	}
	if len(next) == len(history) {
		return nil
	}
	if err := d.ledger.SaveFingerprints(ctx, next); err != nil {
		d.logf("supervise: could not release deduplication entries: %v", err)
		return err
	}
	b.history = next
	return nil
}

func (d *Domain) ResetTaskDigest(ctx context.Context, todo, kind string) {
	b := &d.reservations
	var history map[string]Fingerprint
	stored, err := d.ledger.ReadFingerprints(ctx, &history)
	if err != nil {
		d.logf("supervise: cannot load deduplication history for %s reset (%s): %v", kind, todo, err)
		return
	}
	if !stored {
		history = b.history
	}
	key, _ := FingerprintKey(Signal{Todo: todo, Kind: kind})
	if _, ok := history[key]; !ok {
		return
	}
	next := maps.Clone(history)
	delete(next, key)
	if err := d.ledger.SaveFingerprints(ctx, next); err != nil {
		d.logf("supervise: cannot clear %s deduplication entry for %s: %v", kind, todo, err)
		return
	}
	b.history = next
}
