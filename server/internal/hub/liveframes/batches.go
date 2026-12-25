package liveframes

import (
	"cmp"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const TextBatchDelay = 24 * time.Millisecond

// Batches coalesces growing snapshots of the same turn. The owner serializes
// all calls with delivery, input retirement, and subscriber replay.
type Batches map[[2]string]*TextBatch

type TextBatch struct {
	latest proto.SessionTextDelta
}

// Offer defers a same-turn extension. The first snapshot, a clear and a
// replacement are delivered immediately. A non-nil ticket schedules one flush.
func (b Batches) Offer(key [2]string, before, next proto.SessionTextDelta) (deferDelivery bool, ticket *TextBatch) {
	if stale(before, next) {
		return true, nil
	}
	waiting := b[key]
	if waiting != nil && stale(waiting.latest, next) {
		return true, nil
	}
	if b == nil || before.Text == "" || next.Text == "" || !sameTurn(before, next) ||
		(before.Phase == proto.TurnPhaseThinking) != (next.Phase == proto.TurnPhaseThinking) ||
		!strings.HasPrefix(next.Text, before.Text) {
		delete(b, key)
		return false, nil
	}
	if waiting != nil {
		waiting.latest = next
		return true, nil
	}
	ticket = &TextBatch{latest: next}
	b[key] = ticket
	return true, ticket
}

func stale(before, next proto.SessionTextDelta) bool {
	if order := compareInputs(before, next); order != 0 {
		return order > 0
	}
	return next.Turn != 0 && (next.Turn < before.Turn || next.Turn == before.Turn && next.Rev <= before.Rev)
}

func sameTurn(before, next proto.SessionTextDelta) bool {
	return before.Turn == next.Turn && compareInputs(before, next) == 0
}

// A native turn can restart or repeat as the public transcript advances.
func compareInputs(before, next proto.SessionTextDelta) int {
	if before.InputSeq != 0 && next.InputSeq != 0 {
		return cmp.Compare(before.InputSeq, next.InputSeq)
	}
	return 0
}

// Take makes a timer from an already retired turn harmless. A nil ticket
// flushes the current pending snapshot synchronously at a turn boundary.
func (b Batches) Take(key [2]string, ticket *TextBatch) (proto.SessionTextDelta, bool) {
	next := b[key]
	if next == nil || ticket != nil && next != ticket {
		return proto.SessionTextDelta{}, false
	}
	delete(b, key)
	return next.latest, true
}

// BeforeClear preserves the last coalesced suffix before its native end marker.
func (b Batches) BeforeClear(key [2]string, delta proto.SessionTextDelta) (proto.SessionTextDelta, bool) {
	if waiting := b[key]; waiting == nil || delta.Text != "" || stale(waiting.latest, delta) {
		return proto.SessionTextDelta{}, false
	}
	return b.Take(key, nil)
}

func (b Batches) Forget(machine string) {
	for key := range b {
		if key[0] == machine {
			delete(b, key)
		}
	}
}
