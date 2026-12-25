package readsize

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAWindowPagesThroughTheWholeTranscriptAtRuneBoundaries(t *testing.T) {
	t.Parallel()
	blocks := []string{"Agent: " + strings.Repeat("前", 10) + "\n", "Agent: " + strings.Repeat("z", 30) + "\n"}
	whole := strings.Join(blocks, "")
	tail := Window("head", blocks, nil, 12)
	if !strings.HasPrefix(tail, "window: bytes ") || !strings.HasSuffix(tail, whole[len(whole)-12:]) {
		t.Fatalf("tail %q", tail)
	}
	from := 8 // inside the first rune of the run of three-byte characters
	page := Window("head", blocks, &from, 7)
	body := page[strings.Index(page, "head\n\n")+len("head\n\n"):]
	if !utf8.ValidString(body) || body == "" || !strings.HasPrefix(whole[from:], body[:0]) || len(body) > 7 {
		t.Fatalf("page %q", page)
	}
	past := len(whole) + 10
	if end := Window("head", blocks, &past, 0); !strings.HasSuffix(end, "head\n\n") {
		t.Fatalf("a window past the end is empty: %q", end)
	}
	huge := strings.Repeat("y", 50000)
	if got := Window("h", []string{huge}, nil, 90000); len(got) > 40000+100 {
		t.Fatalf("the window exceeds the full-read cap: %d", len(got))
	}
}

func TestAWindowedReadIsAWholeMessageRead(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("r", 9000) + "THE END"
	p := Page{Items: []proto.Item{{Kind: proto.KindText, Role: "assistant", Text: long}}}
	size := 20
	out := p.Render(Query{MaxChars: size}, "Agent x", "", nil)
	if !strings.Contains(out, "THE END") || strings.Contains(out, strings.Repeat("r", 30)) || !strings.Contains(out, "window: bytes") {
		t.Fatalf("tail read %q", out)
	}
	zero := 0
	if out := p.Render(Query{Offset: &zero, MaxChars: 9500}, "Agent x", "", nil); !strings.Contains(out, "THE END") {
		t.Fatalf("a message longer than the preview was cut: %d bytes", len(out))
	}
	negative := -1
	if _, err := (Query{Offset: &negative}).Params("s"); err == nil {
		t.Fatal("a negative offset was accepted")
	}
}
