package quietturn

import "time"

// turnLog is the turns of one conversation: the one running and the latest ended ones, oldest first.
type turnLog struct {
	open  *turnEntry
	ended []*turnEntry
}

type turnEntry struct {
	id         string
	origin     string
	effects    int
	visibility string // "" while the turn runs
	endedAt    time.Time
}

// verdict is the visibility of a turn of origin with effects owner-visible effects.
func verdict(origin string, effects int) string {
	if (origin == OriginSupervision || origin == OriginRollover) && effects == 0 {
		return Archived
	}
	return Shown
}

// Begin: turn turnID of conversation id started, begun by origin ("owner", "supervision", "schedule", "relay", "wake",
// "system"). A turn still open when another begins is ended first (its end was missed). It says whether that made a
// stamp for the earlier turn.
func (b *Book) Begin(id, turnID, origin string) bool {
	if b == nil || id == "" || turnID == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	log := b.ledger[id]
	if log == nil {
		log = &turnLog{}
		b.ledger[id] = log
	}
	_, stamped := b.endLocked(id)
	log.open = &turnEntry{id: turnID, origin: origin}
	return stamped
}

// End: the turn conversation id had open ended. It returns the stamp the turn is given; false when no turn was open.
func (b *Book) End(id string) (Stamp, bool) {
	if b == nil {
		return Stamp{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.endLocked(id)
}

func (b *Book) endLocked(id string) (Stamp, bool) {
	log := b.ledger[id]
	if log == nil || log.open == nil {
		return Stamp{}, false
	}
	t := log.open
	log.open = nil
	t.visibility = verdict(t.origin, t.effects)
	t.endedAt = b.clock.Now()
	log.ended = append(log.ended, t)
	if len(log.ended) > StampsMost {
		log.ended = append([]*turnEntry(nil), log.ended[len(log.ended)-StampsMost:]...)
	}
	return Stamp{TurnID: t.id, Visibility: t.visibility}, true
}

// effectLocked records an owner-visible effect: on the open turn, or else on the latest ended turn when it ended within
// LateWindow (an archived one turns shown). It says whether a stamp changed.
func (b *Book) effectLocked(id, _ string) bool {
	log := b.ledger[id]
	if log == nil {
		return false
	}
	if log.open != nil {
		log.open.effects++
		return false
	}
	if n := len(log.ended); n > 0 {
		t := log.ended[n-1]
		if b.clock.Now().Sub(t.endedAt) <= LateWindow {
			t.effects++
			if t.visibility == Archived {
				t.visibility = Shown
				return true
			}
		}
	}
	return false
}

// Stamps are the visibilities of the latest ended turns of conversation id by turn id (at most StampsMost).
func (b *Book) Stamps(id string) map[string]string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	log := b.ledger[id]
	if log == nil || len(log.ended) == 0 {
		return nil
	}
	out := make(map[string]string, len(log.ended))
	for _, t := range log.ended {
		out[t.id] = t.visibility
	}
	return out
}

// StampedIDs lists the conversations that have stamps.
func (b *Book) StampedIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for id, log := range b.ledger {
		if len(log.ended) > 0 {
			out = append(out, id)
		}
	}
	return out
}

// StampKeep is how long an ended turn's stamp is kept.
const StampKeep = 24 * time.Hour

// pruneLedger drops the turns that ended more than StampKeep ago, and the conversations left with none.
func (b *Book) pruneLedger(now time.Time) {
	for id, log := range b.ledger {
		kept := log.ended[:0]
		for _, t := range log.ended {
			if now.Sub(t.endedAt) <= StampKeep {
				kept = append(kept, t)
			}
		}
		log.ended = kept
		if len(kept) == 0 && log.open == nil {
			delete(b.ledger, id)
		}
	}
}
