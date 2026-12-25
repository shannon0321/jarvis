package knowledge

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

type sessionDebt struct {
	staleRead   map[string]bool
	emptySearch bool
	nudged      bool
}

func debtKey(machine, session string) string {
	return machine + "\x00" + session
}

// NoteRead records a knowledge_read in durable memory and tracks session debt when the page had
// missing code names, date-staleness, or open disputes.
func (d *Domain) NoteRead(ctx context.Context, machine, session, ref string, needsUpdate bool) {
	if d == nil || session == "" {
		return
	}
	page, _, _ := strings.Cut(ref, "@")
	if page == "" {
		return
	}
	if d.memory != nil {
		if err := d.memory.PutKnowledgeRead(context.WithoutCancel(ctx), machine, session, page, d.now()); err != nil {
			d.logf("knowledge: record a read: %v", err)
		}
	}
	if !needsUpdate {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.ensureDebtLocked(debtKey(machine, session))
	if st.staleRead == nil {
		st.staleRead = map[string]bool{}
	}
	st.staleRead[page] = true
}

// NoteEmptySearch records that session ran a knowledge_search that returned no hits.
func (d *Domain) NoteEmptySearch(machine, session string) {
	if d == nil || session == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureDebtLocked(debtKey(machine, session)).emptySearch = true
}

// NoteFixed clears a session's stale/disputed read debt for the page it patched or disputed.
func (d *Domain) NoteFixed(machine, session, ref string) {
	if d == nil || session == "" {
		return
	}
	page, _, _ := strings.Cut(ref, "@")
	if page == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if st := d.debt[debtKey(machine, session)]; st != nil {
		delete(st.staleRead, page)
	}
}

// NoteCreated clears a session's empty-search debt once it records a new page.
func (d *Domain) NoteCreated(machine, session string) {
	if d == nil || session == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if st := d.debt[debtKey(machine, session)]; st != nil {
		st.emptySearch = false
	}
}

// DebtNudge returns a one-line completion nudge at most once per session, and only when the
// session still has an unfixed stale/disputed read or an unresolved empty search.
func (d *Domain) DebtNudge(machine, session string) string {
	if d == nil || session == "" {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.debt[debtKey(machine, session)]
	if st == nil || st.nudged {
		return ""
	}
	var pages []string
	for page := range st.staleRead {
		pages = append(pages, page)
	}
	slices.Sort(pages)
	if len(pages) == 0 && !st.emptySearch {
		return ""
	}
	st.nudged = true
	switch {
	case len(pages) > 0 && st.emptySearch:
		return fmt.Sprintf("Knowledge note: you read a stale or disputed page without updating it (%s) and hit an empty search; patch or record reusable facts with evidence if worth keeping.",
			strings.Join(pages, ", "))
	case len(pages) > 0:
		return fmt.Sprintf("Knowledge note: you read a stale or disputed page without updating it (%s); patch it with new evidence or note a dispute if you found what changed.",
			strings.Join(pages, ", "))
	default:
		return "Knowledge note: an earlier knowledge_search found nothing; if you learned a reusable fact not obvious from code or git, record it with knowledge_create and evidence."
	}
}

func (d *Domain) ensureDebtLocked(key string) *sessionDebt {
	if d.debt == nil {
		d.debt = map[string]*sessionDebt{}
	}
	st := d.debt[key]
	if st == nil {
		st = &sessionDebt{}
		d.debt[key] = st
	}
	return st
}
