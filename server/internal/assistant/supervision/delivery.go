package supervision

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

func EventIdentity(signal Signal) string {
	if signal.EventID != "" {
		return signal.EventID
	}
	key := signal.Key
	if key == "" {
		key = signal.At.UTC().Format(time.RFC3339Nano)
	}
	return stableID("evt_", signal.Todo, signal.Kind, signal.Machine, signal.Session, key)
}

func stableID(prefix string, parts ...string) string {
	body, _ := json.Marshal(parts)
	hash := sha256.Sum256(body)
	return prefix + hex.EncodeToString(hash[:16])
}

type DeliveryReceipt = todorecord.DeliveryReceipt

func Receipt(signal Signal, binding string, revision int) DeliveryReceipt {
	event := EventIdentity(signal)
	return DeliveryReceipt{
		EventID: event, DeliveryID: stableID("delivery_", event, binding, strconv.Itoa(revision)),
		Binding: binding, Revision: revision,
	}
}

// Delivery is a message to supervisor Agent To that is not confirmed yet. It is saved with each signal the message
// carries before the first send, so every retry, after a restart too, goes under the same ID whatever changed on the
// to-do meanwhile, and the Agent's computer can tell the message it has from a new one.
type Delivery struct {
	AwaitingApplication bool      `json:"awaiting_application,omitempty"`
	ID                  string    `json:"id,omitempty"` // "" while nothing was sent: it waits behind another message to To
	To                  string    `json:"to"`
	Since               time.Time `json:"since"` // when delivery first failed, zero while waiting for an active turn
	Tries               int       `json:"tries,omitempty"`
	Next                time.Time `json:"next,omitzero"` // when To may be tried again
}

// DeliveryTo is the delivery to supervisor Agent to that signal waits in, a new one from now when it has none.
func DeliveryTo(signal Signal, to string, now time.Time) Delivery {
	if d := signal.Delivery; d != nil && d.To == to {
		return *d
	}
	return Delivery{To: to, Since: now}
}

// RetryAfter is how long after its last try a delivery waits: first, then twice as long each time up to half an hour.
func (d Delivery) RetryAfter(first time.Duration) time.Duration {
	return min(first<<min(max(d.Tries-1, 0), 10), 30*time.Minute)
}

// Messages splits the signals for supervisor Agent to into the messages they go in: those of an unconfirmed message
// stay together under its ID, ahead of one new message for the rest.
func Messages[S QueuedSignal[S]](list []S, to string) [][]S {
	var out [][]S
	var rest []S
	at := map[string]int{}
	for _, g := range list {
		d := DeliveryTo(g.SignalValue(), to, time.Time{})
		if d.ID == "" {
			rest = append(rest, g)
			continue
		}
		i, ok := at[d.ID]
		if !ok {
			i, out = len(out), append(out, nil)
			at[d.ID] = i
		}
		out[i] = append(out[i], g)
	}
	if len(rest) > 0 {
		out = append(out, rest)
	}
	return out
}

type deliveryKey struct{}

func WithDelivery(ctx context.Context, receipts map[string][]DeliveryReceipt) context.Context {
	return context.WithValue(ctx, deliveryKey{}, receipts)
}

func DeliveryReceipts(ctx context.Context) map[string][]DeliveryReceipt {
	receipts, _ := ctx.Value(deliveryKey{}).(map[string][]DeliveryReceipt)
	return receipts
}

func DeliveryID(ctx context.Context) string {
	return batchID(DeliveryReceipts(ctx))
}

func batchID(receiptsByTask map[string][]DeliveryReceipt) string {
	var ids []string
	for _, receipts := range receiptsByTask {
		for _, receipt := range receipts {
			ids = append(ids, receipt.DeliveryID)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	switch len(ids) {
	case 0:
		return ""
	case 1:
		return ids[0]
	default:
		return stableID("digest_", ids...)
	}
}

// ReceiptFor finds the identity assigned to this event before a direct dispatch.
func ReceiptFor(ctx context.Context, signal Signal) *DeliveryReceipt {
	event := EventIdentity(signal)
	for _, receipt := range DeliveryReceipts(ctx)[signal.Todo] {
		if receipt.EventID == event {
			return &receipt
		}
	}
	return nil
}
