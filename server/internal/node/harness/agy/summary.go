package agy

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Summary returns the session reduction. Its detached generations use the same
// reducer and append cursor as detail reads, outside the body cache.
func (r *Reader) Summary(ref Ref) (*Projection, error) {
	v, err, _ := r.loads.Do("row\x00"+ref.Root+"\x00"+ref.Conversation, func() (any, error) {
		g, err := r.read(ref, nil, true)
		if g == nil {
			return empty(ref), err
		}
		return g.summary, err
	})
	return v.(*Projection), err
}

func (r *Reader) summaryRow(ref Ref) *generation {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.rows[ref]; e != nil {
		r.rowOrder.MoveToFront(e)
		return e.Value.(*generation)
	}
	return nil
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
		r.rowBytes -= e.Value.(*generation).bytes
		delete(r.rows, g.ref)
		r.rowOrder.Remove(e)
	}
	g.summary = reduced(g.projection)
	if g.overlay.Fork != nil || g.fork != nil {
		return
	}
	row := g
	if !g.projection.rowOnly || g.bytes > maxGenerationBytes {
		row = &generation{ref: g.ref, full: nativeExport{file: g.full.file}, compact: nativeExport{file: g.compact.file},
			overlayFile: g.overlayFile, inputFile: g.inputFile, projection: g.summary, summary: g.summary}
	}
	r.rows[g.ref] = r.rowOrder.PushFront(row)
	r.rowBytes += row.bytes
	for r.rowOrder.Len() > 2048 || r.rowBytes > maxGenerationBytes {
		e := r.rowOrder.Back()
		old := e.Value.(*generation)
		r.rowBytes -= old.bytes
		delete(r.rows, old.ref)
		r.rowOrder.Remove(e)
	}
}

// The reducer has already consumed the stable prefix. Only the items a later
// step can still revise, and the indices into that suffix, need to stay.
func (h *Projection) compactSummary() {
	h.summary, h.usage.first = "", ""
	h.outputs = projectionIndex[string, int]{}
	h.lastText = strings.Clone(textfmt.Clip(h.lastText, 240))
	if h.mapping == nil {
		h.items, h.turns = nil, projectionTurns{}
		return
	}
	prefix := h.turns.prefix
	if prefix == 0 {
		return
	}
	h.items = slices.Clone(h.items[prefix:])
	h.turns.prefix = 0
	h.mapping.calls = slices.Clone(h.mapping.calls)
	for i, call := range h.mapping.calls {
		if call != nil {
			next := *call
			next.item -= prefix
			h.mapping.calls[i] = &next
		}
	}
	for i := range h.mapping.wake {
		h.mapping.wake[i] -= prefix
	}
}

func reduced(h *Projection) *Projection {
	usage := h.usage
	usage.first = ""
	lastText := h.lastText
	if !h.rowOnly {
		lastText = strings.Clone(textfmt.Clip(lastText, 240))
	}
	return &Projection{rowOnly: true, usage: usage, lastText: lastText, doing: h.doing, doingAt: h.doingAt,
		turnError: h.turnError, turnErrorAfterWork: h.turnErrorAfterWork, row: h.row,
		summarySeq: h.summarySeq, rev: h.rev, kind: h.kind, file: h.file, timerIDs: h.timerIDs, token: h.token}
}
