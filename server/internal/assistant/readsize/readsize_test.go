package readsize

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

func TestFitTailKeepsNewestWholeBlocks(t *testing.T) {
	t.Parallel()
	blocks := []string{strings.Repeat("a", 40) + "\n", strings.Repeat("b", 40) + "\n", strings.Repeat("c", 40) + "\n"}
	kept, omitted := FitTail(blocks, 100)
	if kept != blocks[1]+blocks[2] || omitted != 41 {
		t.Fatalf("kept %q omitted %d", kept, omitted)
	}
	if kept, omitted = FitTail(blocks, 1000); kept != strings.Join(blocks, "") || omitted != 0 {
		t.Fatalf("everything fits: %d %d", len(kept), omitted)
	}
}

func TestFitTailCutsOnlyAnOversizedNewestBlockAtARuneBoundary(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("好", 100)
	kept, omitted := FitTail([]string{"old\n", big}, 50)
	if len(kept) > 50 || !utf8.ValidString(kept) || !strings.HasSuffix(big, kept) || omitted != 4+len(big)-len(kept) {
		t.Fatalf("kept %d bytes %q omitted %d", len(kept), kept, omitted)
	}
}

func TestTranscriptBoundsExplicitTurnsUnlessFullIsSet(t *testing.T) {
	t.Parallel()
	var items []proto.Item
	for i := 0; i < 20; i++ {
		items = append(items, proto.Item{Kind: proto.KindText, Role: "user", Text: "question " + strings.Repeat("q", 1500)},
			proto.Item{Kind: proto.KindText, Role: "assistant", Text: "answer " + strings.Repeat("a", 1500)})
	}
	for _, turns := range []int{0, 2, 5} {
		small := Transcript("Agent on box", items, turns, nil)
		if len(small) > TranscriptPreview+200 || !strings.HasPrefix(small, "[") || !strings.Contains(small, "agent_read with full=true") ||
			!strings.Contains(small, "Agent on box\n\n") || !strings.HasSuffix(small, "a\n\n") {
			t.Fatalf("turns=%d without full=true exceeded preview: %d bytes, starts %.120q", turns, len(small), small)
		}
	}
	big := TranscriptWithOptions("Agent on box", items, Options{Turns: 2, Full: true}, nil)
	if len(big) < 30000 || len(big) > 40100 {
		t.Fatalf("full=true read: %d bytes", len(big))
	}
}

func TestTranscriptFinalReplyIsCleanInBoundedFullAndCursorReads(t *testing.T) {
	t.Parallel()
	items := []proto.Item{
		{Kind: proto.KindText, Role: "user", Text: "Huge task prompt " + strings.Repeat("p", 3000)},
		{Kind: proto.KindThinking, Text: "Inspecting files and running tests"},
		{Kind: proto.KindToolUse, ToolName: "run_command", ToolInput: []byte(`{"command":"go test ./..."}`)},
		{Kind: proto.KindToolResult, IsError: true, Text: "FAIL TestCriticalRedLine: assertion failed"},
		{Kind: proto.KindText, Role: "assistant", Text: "Intermediate commentary before fix."},
		{Kind: proto.KindToolUse, ToolName: "edit_file", ToolInput: []byte(`{"file_path":"foo.go"}`)},
		{Kind: proto.KindToolResult, IsError: true, Text: "exit status 2: vet check error"},
		{Kind: proto.KindThinking, Text: "Fixed the remaining error"},
		{Kind: proto.KindText, Role: "assistant", Text: "FINAL_REPLY_MARKER " + strings.Repeat("r", 3800)},
		{Kind: proto.KindText, Role: "assistant", Text: "FINAL_TAIL_MARKER " + strings.Repeat("t", 3800)},
	}
	page := Page{Items: items, ToSeq: new(13), History: "sample"}
	for _, full := range []bool{false, true} {
		for _, since := range []*int{nil, new(2)} {
			out := page.Render(Query{Turns: 2, Mode: "final_reply", Full: full, Since: since}, "Agent on box", "", nil)
			want := "next_seq: 13\nhistory: sample\nAgent on box\n\nAgent: " + items[len(items)-1].Text + "\n\n"
			if out != want {
				t.Fatalf("full=%v, cursor=%v, unexpected reply (%d bytes): %.160s", full, since != nil, len(out), out)
			}
		}
	}
	if out := page.Render(Query{Full: true}, "Agent on box", "", nil); !strings.Contains(out, "✗ exit status 2: vet check error") {
		t.Fatal("default transcript lost the tool error")
	}
	if _, err := (Query{Mode: "invalid"}).Params("s1"); err == nil {
		t.Fatal("invalid mode was not rejected")
	}
}

func TestTurns(t *testing.T) {
	t.Parallel()
	for in, want := range map[int]int{-1: 2, 0: 2, 1: 1, 7: 7, 50: 10} {
		if got := Turns(in); got != want {
			t.Errorf("Turns(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestFitRowsDropsIdleThenShortensThenActiveTailButNeverPinned(t *testing.T) {
	t.Parallel()
	row := func(id string, pinned bool) Row {
		return Row{Full: id + strings.Repeat("x", 90) + "\n", Short: id + "\n", Pinned: pinned}
	}
	groups := []Group{
		{Sticky: true, Rows: []Row{row("n1", true), row("w1", false), row("w2", false)}},
		{Rows: []Row{row("i1", false), row("i2", false)}},
	}
	text, left := FitRows(1000, groups)
	if left[0] != 0 || left[1] != 0 || len(text[1]) != 2 {
		t.Fatalf("everything fits: %v", left)
	}
	text, left = FitRows(380, groups)
	if left[1] != 1 || left[0] != 0 || len(text[0]) != 3 || len(text[1]) != 1 || len(text[0][2]) < 90 {
		t.Fatalf("idle tail goes first: %v %v", left, text)
	}
	text, left = FitRows(200, groups)
	if left[1] != 2 || left[0] != 0 || len(text[0][0]) < 90 || text[0][2] != "w2\n" {
		t.Fatalf("then the last rows are shortened: %v %v", left, text)
	}
	text, left = FitRows(5, groups)
	if left[1] != 2 || left[0] != 2 || len(text[0]) != 1 || !strings.HasPrefix(text[0][0], "n1") {
		t.Fatalf("pinned row dropped: %v %v", left, text)
	}
}

func TestCursorTranslatesToCanonicalHistoryPage(t *testing.T) {
	q := Query{Since: new(12), History: "transcript-one"}
	params, err := q.Params("session")
	if err != nil || params["after_seq"] != 12 || params["turns"] != nil {
		t.Fatalf("invalid delta request: %v, %v", params, err)
	}
	p := Page{ToSeq: new(12), History: "transcript-one"}
	if got := p.Render(q, "heading", "", nil); !strings.HasPrefix(got, "unchanged: true\nnext_seq: 12\n") {
		t.Fatalf("expected unchanged read, got %q", got)
	}
	p.ToSeq = new(13)
	p.MoreAfter = true
	p.Items = []proto.Item{{Seq: 13, Kind: proto.KindText, Text: "New exchange"}}
	if got := p.Render(q, "heading", "", nil); !strings.Contains(got, "next_seq: 13\nhistory: transcript-one\nmore_after: true") ||
		!strings.Contains(got, "New exchange") {
		t.Fatalf("expected an incremental page: %q", got)
	}
	p.History = "transcript-two"
	if got := p.Render(q, "heading", "", nil); !strings.HasPrefix(got, "history_changed:") {
		t.Fatalf("expected cursor invalidation, got %q", got)
	}
}

func TestFullReadReturnsAFinalReplyLongerThanThePreviewCap(t *testing.T) {
	t.Parallel()
	reply := "REPLY_HEAD " + strings.Repeat("长", 12000) + " REPLY_TAIL"
	page := Page{Items: []proto.Item{{Kind: proto.KindText, Role: "assistant", Seq: 9, Text: reply}}, ToSeq: new(9), History: "h1"}
	for _, since := range []*int{nil, new(3)} {
		full := page.Render(Query{Mode: "final_reply", Full: true, Since: since}, "Agent on box", "", nil)
		if !strings.Contains(full, "REPLY_HEAD") || !strings.Contains(full, "REPLY_TAIL") || strings.Contains(full, "message(s) cut") {
			t.Fatalf("cursor=%v: full=true did not return the whole reply (%d bytes)", since != nil, len(full))
		}
		preview := page.Render(Query{Mode: "final_reply", Since: since}, "Agent on box", "", nil)
		if strings.Contains(preview, "REPLY_TAIL") || !strings.Contains(preview, "agent_read with full=true returns them whole") ||
			len(preview) > TranscriptPreview+200 {
			t.Fatalf("cursor=%v: preview did not point at full=true (%d bytes): %.200s", since != nil, len(preview), preview)
		}
	}
	huge := Page{Items: []proto.Item{{Kind: proto.KindText, Role: "assistant", Text: strings.Repeat("x", 60000) + "END"}}, ToSeq: new(2), History: "h2"}
	if out := huge.Render(Query{Full: true, Since: new(1)}, "Agent on box", "", nil); len(out) > 40200 || !strings.HasSuffix(out, "END\n\n") {
		t.Fatalf("a full cursor read left its byte budget: %d bytes", len(out))
	}
}

func TestReplyReceiptIsIndependentOfLaterToolsAndScopedToDeliveredView(t *testing.T) {
	t.Parallel()
	var book readview.Book
	bind := func(id, role string) readview.Scope {
		return book.Bind(readview.WithAccess(t.Context(), role), id, "agent")
	}
	q := Query{Brief: true, Scope: bind("a", "main")}
	page := Page{History: "gen", ToSeq: new(4), Items: []proto.Item{{Kind: proto.KindText, Role: "assistant", Text: "done", Seq: 4}}}
	first := page.Render(q, "head", "", nil)
	_, tail, ok := strings.Cut(first, "reply_version: ")
	if !ok {
		t.Fatal(first)
	}
	q.ReplyVersion, _, _ = strings.Cut(tail, "\n")
	page.Items = append(page.Items, proto.Item{Seq: 5})
	page.ToSeq = new(5)
	check := func(want bool) {
		t.Helper()
		got := page.Render(q, "head", "", nil)
		if strings.Contains(got, "unchanged: true") != want {
			t.Fatal(got)
		}
	}
	check(true)
	page.Partial = true
	check(false)
	page.Partial = false
	q.Full = true
	check(false)
	q.Full = false
	q.Scope = bind("b", "main")
	check(false)
	q.Scope = bind("a", "worker")
	check(false)
	q.Scope = bind("a", "main")
	page.History = "new"
	check(false)
	page.History = "gen"
	book.Reset("a")
	q.Scope = bind("a", "main")
	check(false)
}

func TestHistoryCursorSurvivesPresentationChangesOnly(t *testing.T) {
	t.Parallel()
	var book readview.Book
	bind := func(reader, role string) readview.Scope {
		return book.Bind(readview.WithAccess(t.Context(), role), reader, "target")
	}
	scope := bind("one", "main")
	page := Page{History: "h1", ToSeq: new(5)}
	first := page.Render(Query{Scope: scope, Turns: 4}, "heading", "", nil)
	_, rest, ok := strings.Cut(first, "history: ")
	history, _, _ := strings.Cut(rest, "\n")
	if !ok || history == "" || history == "h1" {
		t.Fatal(first)
	}
	q := Query{Scope: scope, Since: new(5), History: history}
	if got := page.Render(q, "head", "", nil); !strings.HasPrefix(got, "unchanged: true") {
		t.Error(got)
	}
	q.Full = true
	if got := page.Render(q, "head", "", nil); strings.Contains(got, "unchanged:") || strings.Contains(got, "history_changed:") {
		t.Error(got)
	}
	page.ToSeq = new(6)
	page.Items = []proto.Item{{Seq: 6, Role: "assistant", Kind: proto.KindText, Text: "new result"}}
	for _, opt := range []Query{{}, {Full: true}, {Brief: true}, {Mode: "final_reply"}} {
		opt.Scope, opt.Since, opt.History = scope, q.Since, q.History
		if got := page.Render(opt, "head", "", nil); !strings.Contains(got, "new result") || !strings.Contains(got, "next_seq: 6") {
			t.Error(got)
		}
	}
	reject := func(s readview.Scope) {
		t.Helper()
		q.Scope = s
		if got := page.Render(q, "head", "", nil); !strings.HasPrefix(got, "history_changed:") {
			t.Error(got)
		}
	}
	reject(bind("two", "main"))
	reject(bind("one", "supervisor"))
	page.History = "h2"
	reject(scope)
	page.History = "h1"
	book.Reset("one")
	reject(bind("one", "main"))
}

// A repeat read defaults to the compact answer: echoing reply_version without a mode reads the reply alone, and a
// cursor with nothing after it is unchanged even when its history is left out.
func TestRepeatReadDefaultsToTheCompactAnswer(t *testing.T) {
	t.Parallel()
	var book readview.Book
	scope := book.Bind(t.Context(), "reader", "agent")
	page := Page{History: "h1", ToSeq: new(2), Items: []proto.Item{
		{Kind: proto.KindText, Role: "user", Seq: 1, Text: "PLEASE BUILD IT"},
		{Kind: proto.KindText, Role: "assistant", Seq: 2, Text: "built"},
	}}
	_, rest, ok := strings.Cut(page.Render(Query{Brief: true, Scope: scope}, "head", "", nil), "reply_version: ")
	version, _, _ := strings.Cut(rest, "\n")
	if !ok || version == "" {
		t.Fatal(rest)
	}
	repeat := Query{ReplyVersion: version, Scope: scope}
	if got := page.Render(repeat, "head", "", nil); !strings.Contains(got, "unchanged: true") || strings.Contains(got, "PLEASE") {
		t.Fatalf("same reply: %q", got)
	}
	page.Items[1].Text = "built and tested"
	if got := page.Render(repeat, "head", "", nil); !strings.Contains(got, "built and tested") || strings.Contains(got, "PLEASE") {
		t.Fatalf("a changed reply brought the whole transcript: %q", got)
	}
	repeat.Mode = "default"
	if got := page.Render(repeat, "head", "", nil); !strings.Contains(got, "PLEASE") {
		t.Fatalf("an explicit mode was overridden: %q", got)
	}
	empty := Page{History: "h1", ToSeq: new(2)}
	if got := empty.Render(Query{Since: new(2)}, "head", "", nil); !strings.HasPrefix(got, "unchanged: true\nnext_seq: 2\n") {
		t.Fatalf("a cursor without history: %q", got)
	}
}

func TestSinceSeqUsesLargerScanWindowAndIncludeToolOutput(t *testing.T) {
	t.Parallel()
	q := Query{Since: new(600), IncludeToolOutput: true}
	params, err := q.Params("s1")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := params["limit"].(int); got != SinceSeqPageLimit || got < 20 {
		t.Fatalf("since_seq limit = %v, want %d (>=20)", params["limit"], SinceSeqPageLimit)
	}
	page := Page{
		History: "h1",
		ToSeq:   new(602),
		Items: []proto.Item{
			{Seq: 601, Kind: proto.KindToolUse, ToolUseID: "t1", ToolName: "Bash", ToolInput: []byte(`{"command":"go test"}`)},
			{Seq: 602, Kind: proto.KindToolResult, ToolUseID: "t1", ToolName: "Bash", Text: "PASS\nok example 0.2s"},
		},
	}
	withoutOut := page.Render(Query{Since: new(600)}, "head", "", nil)
	if strings.Contains(withoutOut, "ok example") {
		t.Fatalf("default render leaked non-error tool output:\n%s", withoutOut)
	}
	withOut := page.Render(q, "head", "", nil)
	if !strings.Contains(withOut, "✓ PASS") || !strings.Contains(withOut, "ok example 0.2s") {
		t.Fatalf("include_tool_output render missing tool result:\n%s", withOut)
	}
}

// brief reads the last reply alone, cut as a preview or whole with full, as the older mode "final_reply" still does:
// agent_read offers only brief.
func TestBriefReadsTheLastReplyAlone(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 5000) + " END"
	page := Page{Items: []proto.Item{
		{Kind: proto.KindText, Role: "user", Seq: 1, Text: "PLEASE BUILD IT"},
		{Kind: proto.KindText, Role: "assistant", Seq: 2, Text: long},
	}}
	render := func(q Query) (asked, whole bool) {
		out := page.Render(q, "head", "", nil)
		return strings.Contains(out, "PLEASE BUILD IT"), strings.Contains(out, "END")
	}
	for _, c := range []struct {
		q            Query
		asked, whole bool
	}{
		{Query{Brief: true}, false, false},
		{Query{Brief: true, Full: true}, false, true},
		{Query{Mode: "final_reply", Full: true}, false, true},
		{Query{Brief: true, Full: true, Mode: "default"}, true, true},
		{Query{Full: true}, true, true},
	} {
		if asked, whole := render(c.q); asked != c.asked || whole != c.whole {
			t.Errorf("%+v: question shown %v, reply whole %v", c.q, asked, whole)
		}
	}
}

func TestWholeReplyVersionReducesRepeatBytes(t *testing.T) {
	t.Parallel()
	var book readview.Book
	q := Query{Brief: true, Full: true, Scope: book.Bind(t.Context(), "reader", "agent")}
	reply := strings.Repeat("Verified the output.\n", 200)
	page := Page{History: "h", ToSeq: new(1), Items: []proto.Item{{Kind: proto.KindText, Role: "assistant", Text: reply, Seq: 1}}}
	first := page.Render(q, "head", "", nil)
	_, tail, ok := strings.Cut(first, "reply_version: ")
	version, _, _ := strings.Cut(tail, "\n")
	if !ok || version == "" || !strings.Contains(first, strings.TrimSpace(reply)) {
		t.Fatalf("missing version or incomplete reply (%d bytes): %.130s", len(first), first)
	}
	check := Query{Scope: q.Scope, ReplyVersion: version}
	repeat := page.Render(check, "head", "", nil)
	before := len(first) - len("reply_version: "+version+"\n")
	t.Logf("agent_read repeat: full %d bytes, version check %d bytes", before, len(repeat))
	if !strings.HasPrefix(repeat, "unchanged: true") || len(repeat) >= before {
		t.Fatal(repeat)
	}
	q.ReplyVersion = version
	if full := page.Render(q, "head", "", nil); !strings.Contains(full, strings.TrimSpace(reply)) || !strings.Contains(full, "reply_version: "+version) {
		t.Fatal("version suppressed explicit full read")
	}
	check.Scope = book.Bind(t.Context(), "other", "agent")
	if strings.Contains(page.Render(check, "head", "", nil), "unchanged: true") {
		t.Fatal("receipt escaped its reader")
	}
	for _, window := range []Query{{MaxChars: 80}, {Offset: new(1)}, {Since: new(0)}} {
		window.Scope, window.Brief, window.Full = q.Scope, true, true
		if strings.Contains(page.Render(window, "head", "", nil), "reply_version:") {
			t.Fatal("paged read issued a reply version")
		}
	}
	page.Items[0].Text = strings.Repeat("x", textfmt.TranscriptMaxBytes)
	if got := page.Render(q, "head", "", nil); !strings.Contains(got, "earlier part cut") || strings.Contains(got, "reply_version:") {
		t.Fatal("a clipped full read cannot acknowledge the whole reply")
	}
	page.Items[0].Text = reply
	page.MoreAfter = true
	if strings.Contains(page.Render(q, "head", "", nil), "reply_version:") {
		t.Fatal("unfinished page issued a reply version")
	}
}

func TestWholeReplyVersionRequiresCompleteSelectedItems(t *testing.T) {
	t.Parallel()
	var book readview.Book
	q := Query{Scope: book.Bind(t.Context(), "reader", "agent"), Brief: true, Full: true}
	page := Page{History: "h", ToSeq: new(1), Items: []proto.Item{{Kind: proto.KindText, Role: "assistant", Seq: 1, Text: strings.Repeat("x", 24<<10)}}}
	_, tail, _ := strings.Cut(page.Render(q, "head", "", nil), "reply_version: ")
	q.ReplyVersion, _, _ = strings.Cut(tail, "\n")
	page.Items[0].FullSize = 30 << 10
	for _, full := range []bool{true, false} {
		q.Full = full
		if got := page.Render(q, "head", "", nil); strings.Contains(got, "reply_version:") || strings.Contains(got, "unchanged: true") {
			t.Fatalf("source-truncated reply acknowledged (full=%t): %.150s", full, got)
		}
	}
	page.Items = append(page.Items, proto.Item{Kind: proto.KindText, Role: "assistant", Seq: 2, Text: "Finished"})
	page.ToSeq = new(2)
	q.Full = true
	if got := page.Render(q, "head", "", nil); !strings.Contains(got, "reply_version:") || !strings.Contains(got, "Finished") {
		t.Fatalf("earlier truncation suppressed a whole reply: %s", got)
	}
}
