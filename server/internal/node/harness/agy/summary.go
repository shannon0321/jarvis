package agy

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Summary retains only the session reduction. A list miss uses the same step
// reducer as a detail read, without the media and watch indexes or admission
// to the body cache. A resident generation can still advance incrementally.
func (r *Reader) Summary(ref Ref) (*Projection, error) {
	v, err, _ := r.loads.Do("row\x00"+ref.Root+"\x00"+ref.Conversation, func() (any, error) {
		r.mu.Lock()
		var row *generation
		if e := r.rows[ref]; e != nil {
			r.rowOrder.MoveToFront(e)
			row = e.Value.(*generation)
		}
		r.mu.Unlock()
		// Watch acknowledgements belong to full reads, never to detached rows.
		if row.unchanged(nil, 0) {
			return row.projection, nil
		}
		g, err := r.read(ref, nil, true)
		if g == nil {
			return empty(ref), err
		}
		return reduced(g.projection), err
	})
	return v.(*Projection), err
}

// publishRowLocked shares the generation fence with detail reads. Forks
// depend on another ref, so they always use the native chain verifier.
func (r *Reader) publishRowLocked(g *generation) {
	if old := r.rows[g.ref]; old != nil {
		prev := old.Value.(*generation)
		if prev.projection.token == g.projection.token {
			floor := prev.projection.rev
			if !sameFile(prev.full.file, g.full.file) || !sameFile(prev.compact.file, g.compact.file) || !sameFile(prev.overlayFile, g.overlayFile) || !sameFile(prev.inputFile, g.inputFile) {
				floor++
			}
			g.projection.rev = max(g.projection.rev, floor)
		}
	}
	if e := r.rows[g.ref]; e != nil {
		delete(r.rows, g.ref)
		r.rowOrder.Remove(e)
	}
	if g.overlay.Fork != nil || g.fork != nil {
		return
	}
	row := &generation{ref: g.ref, full: nativeExport{file: g.full.file}, compact: nativeExport{file: g.compact.file},
		overlayFile: g.overlayFile, inputFile: g.inputFile,
		projection: reduced(g.projection)}
	r.rows[g.ref] = r.rowOrder.PushFront(row)
	if r.rowOrder.Len() > 2048 {
		e := r.rowOrder.Back()
		delete(r.rows, e.Value.(*generation).ref)
		r.rowOrder.Remove(e)
	}
}

func reduced(h *Projection) *Projection {
	usage := h.usage
	usage.first = ""
	return &Projection{rowOnly: true, usage: usage, lastText: strings.Clone(textfmt.Clip(h.lastText, 240)), doing: h.doing, doingAt: h.doingAt,
		turnError: h.turnError, turnErrorAfterWork: h.turnErrorAfterWork, row: h.row,
		summarySeq: h.summarySeq, rev: h.rev, kind: h.kind, file: h.file, timerIDs: h.timerIDs, token: h.token}
}
