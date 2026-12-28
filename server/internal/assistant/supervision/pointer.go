package supervision

import (
	"sync"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// PointerMost bounds how many waiting reports one tool result names; the rest are named by the next one.
const PointerMost = 3

// Pointers remembers which supervision reports waiting for a conversation its tool results named already, so each is
// named once while it waits. The zero value is ready to use.
type Pointers struct {
	mu    sync.Mutex
	named map[string]map[string]bool // conversation → the waiting reports named, by todo, kind and key
}

// Pointed reports whether a waiting report is worth naming before it is delivered: a completion report, or one that
// waits on the conversation's decision.
func Pointed(g Signal) bool {
	return g.Completion() || g.Kind == "worker_input" || g.Kind == "worker_fault"
}

// NoticeOf is Notice for a queue of the caller's own signal type, as turns each into a Signal.
func NoticeOf[S any](p *Pointers, conversation string, queued []S, as func(S) Signal, title func(todo string) string) string {
	list := make([]Signal, len(queued))
	for i, g := range queued {
		list[i] = as(g)
	}
	return p.Notice(conversation, list, title)
}

// Notice is the line for the tool result conversation gets now: the reports queued for it (queued) that it was not told
// of yet, at most PointerMost; "" when there is none. A report that no longer waits is forgotten.
func (p *Pointers) Notice(conversation string, queued []Signal, title func(todo string) string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	before, kept := p.named[conversation], map[string]bool{}
	var reports []prompts.SupervisionWaitingReport
	for _, g := range queued {
		key := g.Todo + "\x00" + g.Kind + "\x00" + g.Key
		switch {
		case !Pointed(g):
		case before[key]:
			kept[key] = true
		case len(reports) < PointerMost:
			kept[key] = true
			kind := g.Kind
			if g.FaultKind == FaultTaskStalled { // no worker of it failed
				kind = g.FaultKind
			}
			reports = append(reports, prompts.SupervisionWaitingReport{ID: g.Todo, Title: title(g.Todo), Kind: kind})
		}
	}
	if p.named == nil {
		p.named = map[string]map[string]bool{}
	}
	if p.named[conversation] = kept; len(kept) == 0 {
		delete(p.named, conversation)
	}
	if len(reports) == 0 {
		return ""
	}
	return prompts.RenderSupervisionWaiting(prompts.SupervisionWaiting{Reports: reports})
}
