package transcript

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func singleTurnFile(tb testing.TB, lines, textBytes int, prefix ...string) string {
	tb.Helper()
	var data strings.Builder
	data.WriteString(`{"type":"user","uuid":"question","message":{"role":"user","content":"Review the sample"}}` + "\n")
	for _, line := range prefix {
		data.WriteString(line + "\n")
	}
	body := strings.Repeat("x", textBytes)
	for i := range lines {
		fmt.Fprintf(&data, `{"type":"assistant","uuid":"answer-%d","message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`+"\n", i, body)
	}
	path := filepath.Join(tb.TempDir(), "single-turn.jsonl")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		tb.Fatal(err)
	}
	return path
}

func TestLargeClaudeTurnOpensAtATailLineAndPagesBack(t *testing.T) {
	t.Parallel()
	const width, lines = 4 << 10, 100
	path := singleTurnFile(t, lines, 1024)
	f := NewParsedFile(path, Sources{Agent: "claude", WindowBytes: width})
	fresh, span, err := f.RefreshSpan()
	if err != nil || span.From == 0 || span.To != lines+1 || len(fresh) == 0 || fresh[len(fresh)-1].Seq != lines+1 {
		t.Fatalf("cold refresh did not open the tail: span=%+v, items=%d, error=%v", span, len(fresh), err)
	}
	if written := f.offset - f.win.starts[f.base]; written > width {
		t.Fatalf("cold window contains %d bytes, limit %d", written, width)
	}
	if tail := fresh[len(fresh)-1]; tail.Facets == nil || tail.Facets.TurnID != "t1" {
		t.Fatalf("tail lost its original turn: %+v", tail.Facets)
	}
	items, more, _ := f.Page(0, 10)
	if !more || f.base < lines/2 || len(items) != 10 || items[0].Seq != lines-8 {
		t.Fatalf("paging did not read a bounded prefix of the older items: base=%d, count=%d, more=%v", f.base, len(items), more)
	}
	first, more, _ := f.Page(2, 1)
	if more || len(first) != 1 || first[0].Text != "Review the sample" {
		t.Fatalf("first prompt unavailable: %+v, more=%v", first, more)
	}
}

func TestLargeClaudeTurnLinksResultsAcrossTheWindow(t *testing.T) {
	t.Parallel()
	path := singleTurnFile(t, 100, 1024, `{"type":"assistant","uuid":"calls","message":{"role":"assistant","content":[{"type":"tool_use","id":"first-call","name":"Read","input":{"file_path":"sample.txt"}},{"type":"tool_use","id":"second-call","name":"Read","input":{"file_path":"sample.txt"}}]}}`)
	appendResult := func(id string) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := fmt.Fprintf(file, `{"type":"user","uuid":"result-%s","parentUuid":"calls","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"Sample"}]}}`+"\n", id, id)
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			t.Fatalf("append result: %v, close: %v", writeErr, closeErr)
		}
	}
	file := NewParsedFile(path, Sources{Agent: "claude", WindowBytes: 4 << 10})
	for _, id := range []string{"first-call", "second-call"} {
		appendResult(id)
		items, span, err := file.RefreshSpan()
		if err != nil || span.From == 0 || len(items) == 0 {
			t.Fatalf("refresh: span=%+v, items=%d, error=%v", span, len(items), err)
		}
		result := items[len(items)-1]
		if result.Facets == nil || result.Facets.ParentID != id || result.Facets.Tool == nil || result.Facets.TurnID != "t1" {
			t.Fatalf("lost call or turn for %s: %+v", id, result.Facets)
		}
	}
}

func BenchmarkLargeClaudeTurnColdOpen(b *testing.B) {
	path := singleTurnFile(b, 256, 32<<10)
	b.ReportAllocs()
	for b.Loop() {
		f := NewParsedFile(path, Sources{Agent: "claude", WindowBytes: 256 << 10})
		if _, _, err := f.RefreshSpan(); err != nil {
			b.Fatal(err)
		}
	}
}
