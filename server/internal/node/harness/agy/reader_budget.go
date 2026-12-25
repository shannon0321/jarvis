package agy

import (
	"time"
	"unsafe"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sysmon"
)

// The reader keeps the generations it read (folds of both exports, the effective steps and the projection) so the
// next read of a conversation only reads what its files gained. They are kept within three bounds:
//
//   - maxGenerations conversations, the most recently read first: both companions' recent lists and watched panes.
//   - maxGenerationBytes of estimated retained heap, a ceiling above what the lists read again and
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

func (g *generation) held() int64 {
	held := g.bytes
	// A fork holds the parent even if that generation left the LRU.
	if g.fork != nil {
		held += g.fork.held()
	}
	return held
}

// Measure once at publication. Charge slice capacity and the major variable payloads.
// Payloads shared between steps and projected items can be counted twice.
func (g *generation) retainedBytes() int64 {
	p := g.projection
	held := int64(unsafe.Sizeof(*g) + unsafe.Sizeof(*p))
	full, compact := g.full.fold.steps, g.compact.fold.steps
	held += stepBytes(full) + stepBytes(compact) + stepBodyBytes(&p.fullInput)
	if data := unsafe.SliceData(g.effective); data != unsafe.SliceData(full) && data != unsafe.SliceData(compact) {
		held += stepBytes(g.effective)
	}
	held += itemBytes(p.items) + itemBytes(p.workItems)
	held += int64(len(p.token) + len(p.summary) + len(p.lastText) + len(p.doing) + len(p.turnError))
	for id, media := range p.media {
		held += int64(unsafe.Sizeof(media)) + int64(len(id)+len(media.Mime)+len(media.URI)+len(media.Data))
	}
	for _, bucket := range p.stepHashes.buckets {
		held += int64(len(bucket)) * int64(unsafe.Sizeof(int(0))+unsafe.Sizeof([32]byte{}))
	}
	if p.mapping != nil {
		for _, call := range p.mapping.calls {
			if call != nil {
				for key, arg := range call.args {
					held += int64(len(key) + cap(arg))
				}
			}
		}
	}
	// The small sidecars carry overlay texts, receipts and input associations.
	for _, file := range []interface{ Size() int64 }{g.overlayFile, g.inputFile} {
		if file != nil {
			held += min(file.Size(), maxOverlayBytes)
		}
	}
	return held
}

func stepBytes(steps []agyStep) int64 {
	held := int64(cap(steps)) * int64(unsafe.Sizeof(agyStep{}))
	for i := range steps {
		s := &steps[i]
		held += int64(len(s.key)+len(s.branch)+len(s.Type)+len(s.Source)+len(s.Status)+len(s.CreatedAt)+len(s.UpdatedAt)+len(s.backgroundStart)) + stepBodyBytes(s)
	}
	return held
}

func stepBodyBytes(s *agyStep) int64 {
	held := int64(len(s.Content) + len(s.Thinking) + len(s.Error) + len(s.ToolSummary) + len(s.ToolSummaryCamel) + len(s.ClientMsgID) + len(s.Model) + cap(s.Media))
	held += int64(cap(s.ToolCalls)) * int64(unsafe.Sizeof((*nativeCall)(nil)))
	for _, call := range s.ToolCalls {
		if call != nil {
			held += int64(unsafe.Sizeof(*call)) + int64(len(call.Name)+cap(call.Args))
		}
	}
	return held
}

func itemBytes(items []proto.Item) int64 {
	held := int64(cap(items)) * int64(unsafe.Sizeof(proto.Item{}))
	for i := range items {
		it := &items[i]
		held += int64(len(it.ID) + len(it.Text) + len(it.ToolUseID) + len(it.ToolName) + cap(it.ToolInput) + len(it.ClientMsgID))
		if it.Facets != nil {
			held += int64(unsafe.Sizeof(*it.Facets))
		}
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
