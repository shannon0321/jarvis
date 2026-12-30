package parentcloseout

import (
	"testing"
	"time"
)

var epoch = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

func piece(id string, mod func(*Piece)) Piece {
	p := Piece{ID: id, Title: "Piece " + id, Done: true}
	if mod != nil {
		mod(&p)
	}
	return p
}

var openParent = Parent{Open: true, Updated: epoch.Add(-time.Hour)}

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

func TestOnlyAnOpenParentWithFinishedPiecesWakes(t *testing.T) {
	t.Parallel()
	pieces := []Piece{piece("first", nil)}
	if v := Evaluate(epoch, Parent{}, pieces, nil); v.Wake || v.State != "" {
		t.Fatalf("closed parent: %+v", v)
	}
	pieces = append(pieces, Piece{ID: "next"})
	if v := Evaluate(epoch, openParent, pieces, nil); v.Wake || v.State != "" {
		t.Fatalf("open piece: %+v", v)
	}
	pieces[1].Done = true
	if v := Evaluate(epoch, openParent, pieces, nil); !v.Wake || v.State != StateAwaiting {
		t.Fatalf("finished pieces: %+v", v)
	}
}

func TestEvaluateWakeAndReraise(t *testing.T) {
	t.Parallel()
	now := epoch.Add(time.Hour)
	pieces := []Piece{piece("a", nil)}
	own := Parent{Open: true, Updated: epoch}
	first := Evaluate(now, own, pieces, nil)
	if !first.Wake || first.State != StateAwaiting || first.Key != "children:a" {
		t.Fatalf("first: %+v", first)
	}
	m := &Marker{Key: first.Key, At: now, Count: 1}
	at := func(after time.Duration) Verdict {
		now = m.At.Add(after)
		return Evaluate(now, own, pieces, m)
	}
	if v := at(ReraiseAfter - time.Second); v.Wake || v.State != StateAwaiting {
		t.Fatalf("inside the back-off: %+v", v)
	}
	if v := at(ReraiseAfter); !v.Wake || v.Key != "children:a#2" {
		t.Fatalf("after the back-off: %+v", v)
	}
	// a note or a park recorded since the wake, or a new piece, ends it
	noted := own
	noted.Updated = m.At.Add(time.Minute)
	now = m.At.Add(time.Hour)
	if v := Evaluate(now, noted, pieces, m); v.Wake {
		t.Fatalf("noted since the wake: %+v", v)
	}
	parked := own
	parked.Parked = true
	if v := Evaluate(now, parked, pieces, m); v.Wake {
		t.Fatalf("parked: %+v", v)
	}
	if v := Evaluate(now, own, append(pieces, piece("b", nil)), m); !v.Wake || v.Key != "children:a,b" {
		t.Fatalf("a new finished set wakes afresh: %+v", v)
	}
	// at most three wakes; a marker from before re-raising (no count) counts as used up
	m.Count = MaxWakes
	if v := Evaluate(now, own, pieces, m); v.Wake {
		t.Fatalf("fourth wake: %+v", v)
	}
	if v := Evaluate(now, own, pieces, m); v.State != "" {
		t.Fatalf("wakes used up: the parent is unattended again, not awaiting: %+v", v)
	}
	m.Count = 0
	if v := Evaluate(now, own, pieces, m); v.Wake || v.State != "" {
		t.Fatalf("a marker written before the count is used up: %+v", v)
	}
	noted.Updated = m.At.Add(time.Minute)
	m.Count = 1
	if v := Evaluate(now, noted, pieces, m); v.State != "" {
		t.Fatalf("no wake can be raised any more after a note: %+v", v)
	}
}

func TestHeldDeliveryOutlastsTheReviewWakes(t *testing.T) {
	t.Parallel()
	now := epoch.Add(time.Hour)
	held := []Piece{piece("a", nil), piece("b", func(p *Piece) { p.Held = true })}
	first := Evaluate(now, openParent, held, nil)
	if !first.Wake || first.State != StateHolding {
		t.Fatalf("held piece: %+v", first)
	}
	used := &Marker{Key: first.Key, At: now, Count: MaxWakes}
	if v := Evaluate(now, openParent, held, used); v.Wake || v.State != StateHolding {
		t.Fatalf("held after the wakes: %+v", v)
	}
}

func TestParkedParentDefersEvenTheFirstWake(t *testing.T) {
	t.Parallel()
	p := openParent
	p.Parked = true
	pieces := []Piece{piece("a", nil)}
	for _, m := range []*Marker{nil, {Key: "children:older"}, {Key: "children:a", At: epoch, Count: 1}} {
		if v := Evaluate(epoch.Add(ReraiseAfter), p, pieces, m); v.Wake {
			t.Errorf("parked with marker %+v: %+v", m, v)
		}
	}
}
