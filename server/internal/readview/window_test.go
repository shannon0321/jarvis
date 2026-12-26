package readview

import (
	"testing"
	"time"
	"unicode/utf8"
)

func TestWindowPreservesRunesRejectsChangedViewsAndExpires(t *testing.T) {
	t.Parallel()
	var b Book
	now := time.Unix(100, 0)
	data := "ab🌱🌱🌱c"
	const restart = "cursor expired, changed or unavailable. For a read-only tool, call again without cursor"
	for _, view := range []string{"head", "tail"} {
		w := Window{Max: 5, View: view}
		scope := b.Bind(t.Context(), "reader", "one")
		got := ""
		for {
			page, err := w.Slice(data, "v1", scope, now)
			if err != nil || len(page.Text) > 5 || !utf8.ValidString(page.Text) || len(page.Text) == 0 {
				t.Fatal(page, err)
			}
			if view == "head" {
				got += page.Text
			} else {
				got = page.Text + got
			}
			if page.Next == "" {
				break
			}
			w.Cursor = page.Next
			if _, err := w.Slice(data+"x", "v1", scope, now); err == nil || err.Error() != restart {
				t.Fatalf("changed view: %v", err)
			}
			if _, err := w.Slice(data, "v1", scope, now.Add(Lifetime)); err == nil || err.Error() != restart {
				t.Fatalf("expired cursor: %v", err)
			}
		}
		if got != data {
			t.Fatal(got)
		}
	}
}

func TestWindowAdvancesThroughInvalidUTF8InBothDirections(t *testing.T) {
	t.Parallel()
	var b Book
	scope := b.Bind(t.Context(), "reader", "binary")
	now := time.Unix(100, 0)
	for _, view := range []string{"tail", "head"} {
		t.Run(view, func(t *testing.T) {
			for _, data := range []string{"\x80\x80\x80\x80\x80\x80", "abcde\x80\x80\x80\x80\x80\x80\x80\x80\x80\x80xyz", "\x80\x80z", "a🌱🌱🌱b"} {
				w := Window{View: view, Max: 4}
				got := ""
				for steps := 0; steps < len(data); steps++ {
					p, err := w.Slice(data, "v1", scope, now)
					if err != nil || len(p.Text) == 0 || len(p.Text) > w.Max || utf8.ValidString(data) && !utf8.ValidString(p.Text) {
						t.Fatalf("input=%x page=%+v err=%v", data, p, err)
					}
					if view == "head" {
						got += p.Text
					} else {
						got = p.Text + got
					}
					if p.Next == "" {
						break
					}
					if p.Next == w.Cursor {
						t.Fatal("cursor stalled")
					}
					w.Cursor = p.Next
				}
				if got != data {
					t.Fatalf("got %x want %x", got, data)
				}
			}
		})
	}
}
