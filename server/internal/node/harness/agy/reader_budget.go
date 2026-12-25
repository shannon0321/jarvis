package agy

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/sysmon"
)

// The reader keeps the generations it read (folds of both exports, the effective steps and the projection) so the
// next read of a conversation only reads what its files gained. They are kept within three bounds:
//
//   - maxGenerations conversations, the most recently read first: both companions' recent lists and watched panes.
//   - maxGenerationBytes of the export bytes they were read from, a ceiling above what the lists read again and
//     again (a conversation dropped by it is read from the start next time).
//   - generationIdle without a read: a conversation nothing reads anymore (an archived one no list shows, a history
//     opened once, the controller's fork checks at its start) is let go, also when nothing reads at all (sweep).
const maxGenerations = 256

var maxGenerationBytes, generationIdle = func() (int64, time.Duration) {
	limits := sysmon.CacheBudget()
	return limits.Exports, limits.Idle
}()

func (r *Reader) now() time.Time {
	if r.clock == nil {
		return time.Now()
	}
	return r.clock.Now()
}

// held is the size of the files g was read from: what its folds and projection grow with.
func (g *generation) held() int64 {
	held := g.full.length + g.compact.length
	for _, file := range []interface{ Size() int64 }{g.overlayFile, g.inputFile} {
		if file != nil {
			held += file.Size()
		}
	}
	// A fork holds the parent even if that generation left the LRU.
	if g.fork != nil {
		held += g.fork.held()
	}
	return held
}

// trimLocked drops the generations beyond the bounds at now, the least recently read first, and has the sweep come
// back when the oldest one left would be idle. r.mu is held.
func (r *Reader) trimLocked(now time.Time) {
	var held int64
	for e := r.lru.Front(); e != nil; e = e.Next() {
		held += e.Value.(*generation).held()
	}
	for last := r.lru.Back(); last != nil; last = r.lru.Back() {
		g := last.Value.(*generation)
		over := r.lru.Len() > maxGenerations || held > maxGenerationBytes
		if !over && now.Sub(time.Unix(0, g.used.Load())) < generationIdle {
			break
		}
		delete(r.cache, g.ref)
		r.lru.Remove(last)
		held -= g.held()
	}
	if last := r.lru.Back(); last != nil && r.sweep == nil {
		wait := time.Unix(0, last.Value.(*generation).used.Load()).Add(generationIdle).Sub(now)
		r.sweep = time.AfterFunc(max(wait, time.Minute), r.swept)
	}
}

// swept is the sweep: it trims what has gone idle since the last read.
func (r *Reader) swept() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweep = nil
	r.trimLocked(r.now())
}
