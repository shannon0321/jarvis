package readsize

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
)

func TestIncrementalReadKeepsTheLastAcceptedCursor(t *testing.T) {
	t.Parallel()
	text := func(body string) []proto.Item {
		return []proto.Item{{Kind: proto.KindText, Role: "assistant", Text: body}}
	}
	first := Page{Items: text("one"), History: "gen", ToSeq: new(540), MoreAfter: true}
	q := Query{Since: new(500), History: "gen"}
	const want = "next_seq: 540\nhistory: gen\nmore_after: true\nhead\n\nAgent: one\n\n"
	for _, tc := range []struct {
		page Page
		err  error
	}{
		{Page{}, errors.New("read failed")},
		{Page{History: "gen", ToSeq: new(580), Partial: true}, nil},
		{Page{History: "other", ToSeq: new(580)}, nil},
		{Page{History: "gen"}, nil},
		{Page{History: "gen", ToSeq: new(540)}, nil},
		{Page{History: "gen", ToSeq: new(580), Items: text(strings.Repeat("界", 3000))}, nil},
	} {
		got := first.RenderPages(q, "head", "", nil, func(after int) (Page, error) {
			if after != 540 {
				t.Fatalf("after=%d", after)
			}
			return tc.page, tc.err
		})
		if got != want {
			t.Errorf("got %.140q, want %q", got, want)
		}
	}
	// A final reply replaces the earlier one. Its size alone determines
	// whether it fits, even when the old and new replies together do not.
	q.Brief, q.MaxChars = true, 13
	got := first.RenderPages(q, "head", "", nil, func(int) (Page, error) {
		return Page{History: "gen", ToSeq: new(580), Items: text("done")}, nil
	})
	if want := "next_seq: 580\nhistory: gen\nwindow: bytes 0-13 of 13 (offset and max_chars page through it)\nhead\n\nAgent: done\n\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestIncrementalReadDistinguishesLegacyPagesFromExplicitOverlap(t *testing.T) {
	t.Parallel()
	for _, brief := range []bool{false, true} {
		q := Query{Since: new(38), History: "gen", Brief: brief}
		for _, tc := range []struct{ wire, want string }{
			{`{"history":"gen","to_seq":60,"items":[{"kind":"text","role":"assistant","text":"legacy"}]}`, "Agent: legacy\n\n"},
			{`{"history":"gen","from_seq":0,"to_seq":60,"items":[{"seq":38,"kind":"text","role":"assistant","text":"old"}]}`, ""},
			{`{"history":"gen","from_seq":38,"to_seq":60,"items":[{"seq":59,"kind":"text","role":"assistant","text":"new"}]}`, "Agent: new\n\n"},
		} {
			p, err := q.LoadPage(func(out any) error { return json.Unmarshal([]byte(tc.wire), out) })
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Render(q, "head", "", nil); got != "next_seq: 60\nhistory: gen\nhead\n\n"+tc.want {
				t.Errorf("brief=%t page=%s: %q", brief, tc.wire, got)
			}
		}
	}
}

func TestIncrementalReadBoundsEmptyPagesAndAcceptsTheFirstOversizedBlock(t *testing.T) {
	t.Parallel()
	q := Query{Since: new(500), MaxChars: 3}
	p := Page{History: "gen", ToSeq: new(540), MoreAfter: true}
	got := p.RenderPages(q, "head", "", nil, func(after int) (Page, error) {
		return Page{History: "gen", ToSeq: new(after + 40), MoreAfter: true}, nil
	})
	if want := "next_seq: 900\nhistory: gen\nmore_after: true\nwindow: bytes 0-0 of 0 (offset and max_chars page through it)\nhead\n\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	got = p.RenderPages(q, "head", "", nil, func(after int) (Page, error) {
		return Page{History: "gen", ToSeq: new(after + 40), MoreAfter: true, Items: []proto.Item{{Kind: proto.KindNotice, Text: "abc"}}}, nil
	})
	if want := "next_seq: 580\nhistory: gen\nmore_after: true\nwindow: bytes 3-6 of 6 (offset and max_chars page through it)\nhead\n\nc)\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBriefPagePreservesSourceCutsAndNonemptyHiddenWork(t *testing.T) {
	t.Parallel()
	var book readview.Book
	q := Query{Brief: true, Scope: book.Bind(t.Context(), "reader", "agent")}
	p, err := q.LoadPage(func(out any) error {
		return json.Unmarshal([]byte(`{"history":"g","to_seq":506,"items":[{"seq":505,"kind":"text","role":"assistant","text":"answer","full_size":80},{"seq":506,"kind":"text","role":"assistant","text":"checking","narration":true}]}`), out)
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "next_seq: 506\nhistory: " + q.SignedHistory("g", 506) + "\n" + CutNotice(1) + "head\n\nAgent: answer\n\n"
	if got := p.Render(q, "head", "", nil); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	q = Query{Brief: true, Since: new(506)}
	p, err = q.LoadPage(func(out any) error {
		return json.Unmarshal([]byte(`{"history":"g","to_seq":506,"items":[{"kind":"tool_result","text":"done"}]}`), out)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := p.Render(q, "head", "", nil), "next_seq: 506\nhistory: g\nhead\n\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
