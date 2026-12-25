package parentcloseout

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

var epoch = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

func piece(id string, mod func(*Piece)) Piece {
	p := Piece{ID: id, Title: "Piece " + id, Done: true, Dispatched: true, Changed: epoch}
	if mod != nil {
		mod(&p)
	}
	return p
}

var openParent = Parent{Open: true, Updated: epoch.Add(-time.Hour)}

func TestContainerIdentity(t *testing.T) {
	t.Parallel()
	pieces := []Piece{piece("a", nil), piece("b", nil)}
	for name, tc := range map[string]struct {
		parent Parent
		pieces []Piece
		want   bool
	}{
		"plain request":      {openParent, pieces, true},
		"own criteria":       {Parent{Open: true, HasLedger: true}, pieces, false},
		"own agent":          {Parent{Open: true, OwnAgent: true}, pieces, false},
		"ask":                {Parent{Open: true, NeverWake: true}, pieces, false},
		"concern":            {Parent{Open: true, NeverAutoClose: true}, pieces, false},
		"held piece":         {openParent, []Piece{piece("a", nil), piece("b", func(p *Piece) { p.Held = true })}, false},
		"undispatched piece": {openParent, []Piece{piece("a", nil), piece("b", func(p *Piece) { p.Dispatched = false })}, false},
		"no pieces":          {openParent, nil, false},
	} {
		if got := IsContainer(tc.parent, tc.pieces); got != tc.want {
			t.Errorf("%s: IsContainer = %v, want %v", name, got, tc.want)
		}
	}
}

func TestReady(t *testing.T) {
	t.Parallel()
	cancelled := func(p *Piece) { p.Cancelled = true }
	failed := func(p *Piece) { p.StartFailed = true }
	open := func(p *Piece) { p.Done = false }
	for name, tc := range map[string]struct {
		pieces []Piece
		want   bool
	}{
		"all accepted":              {[]Piece{piece("a", nil), piece("b", nil)}, true},
		"one cancelled":             {[]Piece{piece("a", nil), piece("b", cancelled), piece("c", nil)}, true},
		"only cancelled":            {[]Piece{piece("a", cancelled)}, false},
		"one open":                  {[]Piece{piece("a", nil), piece("b", open)}, false},
		"failed start blocks":       {[]Piece{piece("a", nil), piece("b", failed)}, false},
		"failed start replaced":     {[]Piece{piece("a", nil), piece("b", func(p *Piece) { failed(p); p.Title = "Piece a" })}, true},
		"no pieces":                 {nil, false},
		"cancelled failed is ended": {[]Piece{piece("a", nil), piece("b", func(p *Piece) { failed(p); cancelled(p) })}, true},
	} {
		if got := Ready(tc.pieces); got != tc.want {
			t.Errorf("%s: Ready = %v, want %v", name, got, tc.want)
		}
	}
}

func TestEvaluateSettleWindowAndContainer(t *testing.T) {
	t.Parallel()
	now := epoch.Add(SettleWindow - time.Second)
	pieces := []Piece{piece("a", nil), piece("b", nil)}

	if v := Evaluate(now, openParent, pieces, nil); v.Action != ActionWait || v.State != StateClosing || !v.Container {
		t.Fatalf("inside the window: %+v", v)
	}
	now = epoch.Add(SettleWindow)
	if v := Evaluate(now, openParent, pieces, nil); v.Action != ActionClose {
		t.Fatalf("after the window: %+v", v)
	}
	// a piece attached or changed restarts the window
	pieces = append(pieces, piece("c", func(p *Piece) { p.Changed = now.Add(-time.Second) }))
	if v := Evaluate(now, openParent, pieces, nil); v.Action != ActionWait {
		t.Fatalf("a piece changed a second ago: %+v", v)
	}
	// still open piece: nothing at all
	pieces[2].Done = false
	if v := Evaluate(now, openParent, pieces, nil); v.Action != ActionNone || v.State != "" {
		t.Fatalf("open piece: %+v", v)
	}
	pieces[2].Done = true
	now = now.Add(time.Hour)
	// held by a future reminder or due date; reopened by the owner after the pieces ended
	held := openParent
	held.HoldUntil = now.Add(time.Minute)
	if v := Evaluate(now, held, pieces, nil); v.Action != ActionNone || v.State != "" {
		t.Fatalf("future reminder: %+v", v)
	}
	reopened := openParent
	reopened.Reopened = now.Add(-time.Minute)
	if v := Evaluate(now, reopened, pieces, nil); v.Action != ActionNone {
		t.Fatalf("reopened by the owner: %+v", v)
	}
	// not open, active Agent, an ask or outside decision
	for _, p := range []Parent{{}, {Open: true, HasAgent: true}, {Open: true, NeverWake: true}} {
		if v := Evaluate(now, p, pieces, nil); v.Action != ActionNone {
			t.Fatalf("%+v: %+v", p, v)
		}
	}
}

func TestEvaluateWakeAndReraise(t *testing.T) {
	t.Parallel()
	now := epoch.Add(time.Hour)
	pieces := []Piece{piece("a", nil)}
	own := Parent{Open: true, HasLedger: true, Updated: epoch}
	first := Evaluate(now, own, pieces, nil)
	if first.Action != ActionWake || first.State != StateAwaiting || first.Container || first.Key != "children:a" {
		t.Fatalf("first: %+v", first)
	}
	m := &Marker{Key: first.Key, At: now, Count: 1}
	at := func(after time.Duration) Verdict {
		now = m.At.Add(after)
		return Evaluate(now, own, pieces, m)
	}
	if v := at(ReraiseAfter - time.Second); v.Action != ActionNone || v.State != StateAwaiting {
		t.Fatalf("inside the back-off: %+v", v)
	}
	if v := at(ReraiseAfter); v.Action != ActionWake || v.Key != "children:a#2" {
		t.Fatalf("after the back-off: %+v", v)
	}
	// a note or a park recorded since the wake, or a new piece, ends it
	noted := own
	noted.Updated = m.At.Add(time.Minute)
	now = m.At.Add(time.Hour)
	if v := Evaluate(now, noted, pieces, m); v.Action != ActionNone {
		t.Fatalf("noted since the wake: %+v", v)
	}
	parked := own
	parked.Parked = true
	if v := Evaluate(now, parked, pieces, m); v.Action != ActionNone {
		t.Fatalf("parked: %+v", v)
	}
	if v := Evaluate(now, own, append(pieces, piece("b", nil)), m); v.Action != ActionWake || v.Key != "children:a,b" {
		t.Fatalf("a new finished set wakes afresh: %+v", v)
	}
	// at most three wakes; a marker from before re-raising (no count) counts as used up
	m.Count = MaxWakes
	if v := Evaluate(now, own, pieces, m); v.Action != ActionNone {
		t.Fatalf("fourth wake: %+v", v)
	}
	if v := Evaluate(now, own, pieces, m); v.State != "" {
		t.Fatalf("wakes used up: the parent is unattended again, not awaiting: %+v", v)
	}
	m.Count = 0
	if v := Evaluate(now, own, pieces, m); v.Action != ActionNone || v.State != "" {
		t.Fatalf("a marker written before the count is used up: %+v", v)
	}
	noted.Updated = m.At.Add(time.Minute)
	m.Count = 1
	if v := Evaluate(now, noted, pieces, m); v.State != "" {
		t.Fatalf("no wake can be raised any more after a note: %+v", v)
	}
}

// A concern is never closed by the hub, but its conversation is woken to report once its pieces are done; a request
// whose piece went out short of live is no container: it is held, and stays holding after its wakes are used up.
func TestEvaluateConcernAndHeldPieces(t *testing.T) {
	t.Parallel()
	now := epoch.Add(time.Hour)
	concern := Parent{Open: true, NeverAutoClose: true, Updated: epoch}
	if v := Evaluate(now, concern, []Piece{piece("a", nil)}, nil); v.Action != ActionWake || v.Container || v.State != StateAwaiting {
		t.Fatalf("concern: %+v", v)
	}
	held := []Piece{piece("a", nil), piece("b", func(p *Piece) { p.Held = true })}
	first := Evaluate(now, openParent, held, nil)
	if first.Action != ActionWake || first.Container || first.State != StateHolding {
		t.Fatalf("held piece: %+v", first)
	}
	used := &Marker{Key: first.Key, At: now, Count: MaxWakes}
	if v := Evaluate(now, openParent, held, used); v.Action != ActionNone || v.State != StateHolding {
		t.Fatalf("held after the wakes: %+v", v)
	}
}

func TestRollUp(t *testing.T) {
	t.Parallel()
	text := RollUp(i18n.En, []Piece{
		piece("a", func(p *Piece) { p.Title, p.Criteria, p.Met, p.PRs = "API", 3, 3, []string{"https://x/pull/1"} }),
		piece("b", func(p *Piece) { p.Title = "UI" }),
		piece("c", func(p *Piece) { p.Title, p.Cancelled, p.CancelReason = "Docs", true, "no longer\nneeded" }),
	})
	for _, want := range []string{"2 accepted, 1 cancelled", "- API: accepted, 3/3 criteria met (delivery: https://x/pull/1)", "- UI: accepted\n", "- Docs: cancelled (no longer needed)"} {
		if !strings.Contains(text+"\n", want) {
			t.Errorf("roll-up lacks %q:\n%s", want, text)
		}
	}
}
