package todoread

import (
	"cmp"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// What todo_list filters, sorts and prints beyond a to-do's own metadata (List.MatchesMetadata): when it was made,
// changed and done, its stage, pull request and delivery, the repositories linked to it, and why it waits on the
// owner. The caller gathers them (Facts); Select and ListLine only read them.

// Facts are one to-do's details for the list.
type Facts struct {
	Created, Updated time.Time
	Done, Pinned     *time.Time
	// Repos is how many repositories are linked to it; PR its current pull request (URL "" for none) and MorePRs how
	// many earlier ones it named.
	Repos   int
	PR      PR
	MorePRs int
	// Stage is how far its work got ("" not known); Delivery and Gate how far its finished work went out and what
	// holds it.
	Stage, Delivery, Gate string
	// Needs is why it waits on the owner (NeedsOwner), nil when it does not.
	Needs []string
}

// PR is what is known of a pull request: its link and, once checked, its state, review and checks.
type PR struct {
	URL, State, Review, Checks string
	Draft, Conflicts           bool
}

// Linked: a repository or a pull request is linked to the to-do.
func (f Facts) Linked() bool { return f.Repos > 0 || f.PR.URL != "" || f.MorePRs > 0 }

// The reasons a to-do waits on the owner, in the order a line prints them.
const (
	NeedDecision = "decision" // an entry of the owner's decision queue is pending
	NeedCard     = "card"     // a card of one of its agents waits on the owner
	NeedAsk      = "ask"      // a decision is asked on the to-do itself
	NeedQuestion = "question" // its supervisor's question waits on Main or the owner (Main's move, once a view says so)
	NeedHeld     = "held"     // its finished work is held until the owner unblocks it
	NeedPersonal = "personal" // the owner's own to-do: no agent works on it
)

// NeedsFacts are what NeedsOwner reads of one to-do.
type NeedsFacts struct {
	Done bool
	// Actor is whose move the to-do is (its view's next_actor), and Why the view's reason; "" when no view was worked
	// out (the to-dos could not be read with their runs).
	Actor, Why string
	// Decisions and Cards count its pending queue decisions and the cards waiting on the owner.
	Decisions, Cards int
	// Ask: a decision is asked on it; Question: its supervisor's question is open; Held: finished work waits for the
	// owner to unblock it; Personal: a to-do of the owner's own (neither a task nor worked on by an agent).
	Ask, Question, Held, Personal bool
}

// NeedsOwner is why a to-do waits on the owner: nil for a done one, for one whose next move its view gives someone
// else (Main, its supervisor, the system or an outside party), and for one that waits on nobody. A move its view gives
// the owner for a reason none of the listed ones names (an interrupted run, a failed start, a reply in words) is named
// by the view's reason.
func NeedsOwner(f NeedsFacts) []string {
	if f.Done || f.Actor != "" && f.Actor != assistantwire.TodoNextActorOwner {
		return nil
	}
	var out []string
	for _, r := range []struct {
		on   bool
		name string
	}{{f.Decisions > 0, NeedDecision}, {f.Cards > 0, NeedCard}, {f.Ask, NeedAsk}, {f.Question, NeedQuestion}, {f.Held, NeedHeld}, {f.Personal, NeedPersonal}} {
		if r.on {
			out = append(out, r.name)
		}
	}
	if len(out) == 0 && f.Actor == assistantwire.TodoNextActorOwner {
		out = append(out, f.Why)
	}
	return out
}

// when is the time sort orders by and the window bounds.
func (a List) when(f Facts) (time.Time, bool) {
	switch a.Sort {
	case SortCreated:
		return f.Created, true
	case SortDone:
		if f.Done == nil {
			return time.Time{}, false
		}
		return *f.Done, true
	}
	return f.Updated, true
}

// Select keeps the to-dos of list in a's time window that are (or are not) linked to a repository and wait (or do
// not) on the owner, sorts them, and returns the page a.Offset starts with the number that matched.
func Select[T any](a List, list []T, facts func(T) Facts) (page []T, total int) {
	out := slices.DeleteFunc(slices.Clone(list), func(t T) bool {
		f := facts(t)
		if a.HasRepos != nil && *a.HasRepos != f.Linked() || a.NeedsOwner != nil && *a.NeedsOwner != (len(f.Needs) > 0) {
			return true
		}
		if a.From.IsZero() && a.To.IsZero() {
			return false
		}
		at, ok := a.when(f)
		return !ok || !a.From.IsZero() && at.Before(a.From) || !a.To.IsZero() && !at.Before(a.To)
	})
	slices.SortStableFunc(out, func(x, y T) int {
		fx, fy := facts(x), facts(y)
		if a.Sort == SortDefault {
			return Compare(fx.Done, fx.Pinned, fx.Created, fy.Done, fy.Pinned, fy.Created)
		}
		tx, okx := a.when(fx)
		ty, oky := a.when(fy)
		if okx != oky {
			if okx {
				return -1
			}
			return 1
		}
		if !okx {
			return fy.Updated.Compare(fx.Updated)
		}
		return cmp.Or(ty.Compare(tx), fy.Created.Compare(fx.Created))
	})
	total = len(out)
	if a.Offset >= total {
		return nil, total
	}
	return out[a.Offset:min(total, a.Offset+a.Limit)], total
}

// listDay and listMoment are how a list line writes a day and a moment: with the year, so neither is guessed.
const (
	listDay    = "2006-01-02"
	listMoment = "2006-01-02 15:04"
)

// ListLine is Line followed by the facts the list adds: when the to-do was made, last changed and done, its stage,
// pull request and delivery, its linked repositories, and why it waits on the owner.
func ListLine(d LineData, f Facts, loc *time.Location, layout string) string {
	var b strings.Builder
	b.WriteString(Line(d, loc, layout))
	if !f.Created.IsZero() {
		fmt.Fprintf(&b, " · created %s", f.Created.In(loc).Format(listDay))
	}
	if !f.Updated.IsZero() {
		fmt.Fprintf(&b, " · updated %s", f.Updated.In(loc).Format(listMoment))
	}
	if f.Done != nil {
		fmt.Fprintf(&b, " · done %s", f.Done.In(loc).Format(listMoment))
	}
	if f.Stage != "" {
		fmt.Fprintf(&b, " · stage %s", f.Stage)
	}
	if s := prSummary(f.PR); s != "" {
		b.WriteString(" · " + s)
	}
	if f.MorePRs > 0 {
		fmt.Fprintf(&b, " (+%d earlier PR)", f.MorePRs)
	}
	if f.Delivery != "" {
		fmt.Fprintf(&b, " · delivery %s", f.Delivery)
		if f.Gate != "" {
			fmt.Fprintf(&b, " (held: %s)", textfmt.Clip(textfmt.OneLine(f.Gate), 60))
		}
	}
	if f.Repos > 0 {
		fmt.Fprintf(&b, " · repos %d", f.Repos)
	}
	if len(f.Needs) > 0 {
		b.WriteString(" · needs owner: " + strings.Join(f.Needs, ", "))
	}
	return b.String()
}

// prSummary is a pull request in a few words: where it is ("repo#12", "repo!7" for a merge request) and, once
// checked, its state, review, checks and conflicts.
func prSummary(p PR) string {
	if p.URL == "" {
		return ""
	}
	parts := []string{"PR " + prRef(p.URL)}
	state := p.State
	if p.Draft {
		state = strings.TrimSpace(state + " draft")
	}
	for _, v := range []string{state, prefixed("review ", p.Review), prefixed("checks ", p.Checks)} {
		if v = strings.TrimSpace(v); v != "" {
			parts = append(parts, v)
		}
	}
	if p.Conflicts {
		parts = append(parts, "conflicts")
	}
	return strings.Join(parts, ", ")
}

func prefixed(prefix, v string) string {
	if v = strings.TrimSpace(v); v == "" {
		return ""
	}
	return prefix + v
}

// prRef shortens a pull request link to repo#number (repo!number for a merge request); any other link is kept,
// clipped.
func prRef(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err == nil && u.Host != "" {
		seg := strings.Split(strings.Trim(u.Path, "/"), "/")
		for i := len(seg) - 2; i >= 1; i-- {
			kind, n := seg[i], seg[i+1]
			if _, err := strconv.Atoi(n); err != nil {
				continue
			}
			repo := seg[i-1]
			if repo == "-" && i >= 2 { // GitLab: group/repo/-/merge_requests/7
				repo = seg[i-2]
			}
			switch kind {
			case "pull", "pulls":
				return repo + "#" + n
			case "merge_requests":
				return repo + "!" + n
			}
		}
	}
	return textfmt.Clip(textfmt.OneLine(raw), 80)
}

// boundOf reads one end of the window (end: until), "" for none.
func boundOf(name, v string, now time.Time, loc *time.Location, end bool) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	if d, ok := agoOf(v); ok {
		return now.Add(-d), nil
	}
	if day, err := time.ParseInLocation(listDay, v, loc); err == nil {
		if end {
			return day.AddDate(0, 0, 1), nil
		}
		return day, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", listMoment} {
		if t, err := time.ParseInLocation(layout, v, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%s %q: use RFC 3339 (2026-12-07T09:00:00+08:00), a day (2026-12-07), "+
		"\"2026-12-07 09:00\" or how long ago (30m, 24h, 7d, 2w)", name, v)
}

// agoOf reads how long ago: 30m / 24h / 1h30m (any Go duration), 7d or 2w; never negative.
func agoOf(v string) (time.Duration, bool) {
	for unit, size := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if n, ok := strings.CutSuffix(v, unit); ok {
			k, err := strconv.Atoi(n)
			if err != nil || k < 0 || int64(k) > math.MaxInt64/int64(size) {
				return 0, false
			}
			return time.Duration(k) * size, true
		}
	}
	d, err := time.ParseDuration(v)
	return d, err == nil && d >= 0
}
