package assistant

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistant/digestfmt"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func encodeDigestSignals(list []superviseSignal) string {
	raw, _ := json.Marshal(list)
	return string(raw)
}

func decodeDigestSignals(raw string) ([]superviseSignal, bool) {
	return digestfmt.DecodeSignals[superviseSignal](raw)
}

func (s *Service) runTargets(signals []superviseSignal, reviewer string) supervision.Targets {
	targets := make(supervision.Targets)
	for _, signal := range signals {
		specUpdated := s.withSpecNotices([]prompts.SuperviseEntry{{ID: signal.Todo, Kind: signal.Kind}}, reviewer)[0].SpecChange != nil
		targets.AddSignal(signal.Todo, signal.Kind, specUpdated)
		targets.Add(signal.Todo, signal.FaultKind) // what was wrong, beside that something was
	}
	return targets
}

// Keep the same rendering for initial dispatch and a queue that has waited while tasks changed.
func (s *Service) renderQueuedDigest(ctx context.Context, to string, list []prompts.SuperviseEntry, dst ...*relayMsg) string {
	entries := s.withSpecNotices(digestfmt.Sorted(slices.Clone(list)), to)
	receipt := s.supervise.seenRules.Prepare(to, entries)
	if len(dst) > 0 {
		dst[0].reviewReceipt = receipt
	}
	return prompts.RenderSupervise(prompts.Supervise{Entries: entries, Level: supervisionTriage})
}

func (s *Service) recheckDigestTo(ctx context.Context, cfg Settings, g superviseSignal) string {
	return s.reviewTo(cfg, g, supervision.ResolveDigestTarget(s.routeInput(ctx, cfg, g, true, nil)))
}

// Recheck structured queue entries at the last delivery boundary. Unknown task state keeps the original queue.
// Legacy text-only entries retain their behavior; their task facts cannot safely be reconstructed from prose.
func (s *Service) recheckQueuedDigest(ctx context.Context, to string, msg relayMsg) (relayMsg, bool, bool) {
	var signals []superviseSignal
	if msg.Signals == "" {
		return msg, false, false
	}
	if err := json.Unmarshal([]byte(msg.Signals), &signals); err != nil || len(signals) == 0 {
		return msg, false, true
	}
	original := slices.Clone(signals)
	signals = slices.DeleteFunc(signals, func(g superviseSignal) bool { return !g.Deliverable() })
	if len(signals) == 0 {
		return msg, true, false
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return msg, false, true
	}
	here, web := s.settings(ctx), s.webBase(ctx)
	told := func(g superviseSignal) bool { return s.toldWithTask(here, g, to) }
	original, signals = slices.DeleteFunc(original, told), slices.DeleteFunc(signals, told)
	groups, ready := supervision.RecheckQueued(signals, s.currentSupervisorSignal, func(g superviseSignal) (prompts.SuperviseEntry, bool, bool) {
		if g.Kind == sigParentCloseout {
			if t, ok := s.todoNow(g.Todo); ok && t.DoneAt == nil {
				if _, _, _, err := s.closeoutPrepare(ctx, t); err != nil {
					return prompts.SuperviseEntry{}, false, true
				}
			}
		}
		return s.digestEntryWithDeferral(ctx, g, web, msg.TriedAt.IsZero())
	}, func(g superviseSignal) string {
		// A reassigned worker needs the ordinary dispatcher instead of its old conversation.
		if _, handled, _ := s.leaderRoute(g); handled {
			return ""
		}
		return s.recheckDigestTo(ctx, here, g)
	})
	if !ready {
		return msg, false, true
	}
	if len(groups) == 0 {
		return msg, true, false
	}
	if !msg.TriedAt.IsZero() {
		remaining := groups[to].Signals
		if len(groups) != 1 || len(remaining) == 0 {
			return msg, false, true
		}
		if slices.EqualFunc(original, remaining, func(a, b superviseSignal) bool {
			return a.id() == b.id() && a.Key == b.Key && a.Epoch == b.Epoch && slices.Equal(a.Cards, b.Cards)
		}) {
			return msg, false, false
		}
		// After the transcript checks, retry the surviving subset under the same delivery ID.
		if msg.Looks < relayLookLimit || len(remaining) >= len(original) {
			return msg, false, true
		}
	}
	next := msg
	next.OnceID = relayMsgID(to, msg)
	next.setDigest(to == here.Main, groups[to].Signals)
	if len(groups[to].Signals) > 0 {
		next.Text = s.renderQueuedDigest(ctx, to, groups[to].Entries, &next)
	}
	// Render before taking the queue lock: rendering may read other service state.
	moved := map[string]relayMsg{}
	for target, group := range groups {
		list := group.Signals
		if target == to {
			continue
		}
		m := msg
		m.OnceID = "" // another destination is a separate delivery
		m.Text = s.renderQueuedDigest(ctx, target, group.Entries, &m)
		m.setDigest(target == here.Main, list)
		moved[target] = m
	}
	b := &s.relays
	b.mu.Lock()
	q := b.st.Queue[to]
	if len(q) == 0 || q[0] != msg {
		b.mu.Unlock()
		return msg, false, true
	}
	state := b.st
	state.Queue = maps.Clone(b.st.Queue)
	for target, m := range moved {
		state.Queue[target] = append(slices.Clone(state.Queue[target]), m)
	}
	if len(groups[to].Signals) > 0 {
		state.Queue[to] = slices.Clone(q)
		state.Queue[to][0] = next
	} else {
		state.Queue[to] = slices.Clone(q[1:])
		if len(state.Queue[to]) == 0 {
			delete(state.Queue, to)
		}
	}
	// Save moves and the corresponding source removal together, before anything can send the new payload.
	if st := s.store(); st != nil {
		if err := st.PutSetting(ctx, relayKey, state); err != nil {
			b.mu.Unlock()
			return msg, false, true
		}
	}
	b.st = state
	b.mu.Unlock()
	return next, len(groups[to].Signals) == 0, false
}

// Read the payload that is actually queued, rather than the last in-memory digest (which may have drained).
func (s *Service) queuedDigestSignals(to string) []superviseSignal {
	return s.queuedDigest(to, nil)
}

// During handoff all supervision waits for the same first turn, so a question and a review
// travel in one digest. Otherwise only a question may enter an already running turn.
func (b *relayBook) sameDigest(to string, review, queuedReview bool) bool {
	return review == queuedReview || b.rollover.HandingOver(to)
}

// A merge targets one compatible relay. The pending notice lists both kinds.
func (s *Service) queuedDigest(to string, review *bool) []superviseSignal {
	// A pre-signals relay has no structured payload, so retain the legacy book's fallback without nesting the locks in
	// the opposite order from signalReplacing (supervise.mu → relays.mu). The queue is still checked under relays.mu;
	// if it changed meanwhile, its current structured payload wins and this snapshot is not used.
	s.supervise.mu.Lock()
	legacy := slices.Clone(s.supervise.Queued[to])
	s.supervise.mu.Unlock()
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return nil
	}
	var out []superviseSignal
	for _, msg := range b.st.Queue[to] {
		if msg.Tool != superviseTool || review != nil && (msg.stopped(to) || !b.sameDigest(to, *review, msg.MainReview)) {
			continue
		}
		list := legacy
		if msg.Signals != "" {
			list, _ = decodeDigestSignals(msg.Signals)
		}
		if review != nil {
			return list
		}
		out = append(out, list...)
	}
	return out
}
