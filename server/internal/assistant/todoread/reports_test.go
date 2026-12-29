package todoread

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// A read that did not ask for reports writes nothing; one that asked says when there are none; each report shows its
// kind, time and text up to ReportRunes runes (CJK one each), its lines indented, and its evidence.
func TestWriteReportsShowsKindTimeAndTextUpToReportRunes(t *testing.T) {
	t.Parallel()
	var none strings.Builder
	WriteReports(&none, nil, time.UTC, "2006-01-02 15:04")
	if none.Len() != 0 {
		t.Fatalf("reports not asked for were written: %q", none.String())
	}
	WriteReports(&none, ReadReports(nil), time.UTC, "2006-01-02 15:04")
	if none.String() != "reports: none kept\n" {
		t.Fatalf("no reports: %q", none.String())
	}
	at := time.Date(2026, 12, 9, 12, 30, 0, 0, time.UTC)
	long := strings.Repeat("进展", ReportRunes) + "CUT_OFF"
	body := func(v map[string]any) json.RawMessage { b, _ := json.Marshal(v); return b }
	rows := []managerstore.FeedRow{
		{At: at, Kind: "report", Body: body(map[string]any{"kind": "done", "text": "first line\nsecond line", "evidence": []string{"go test ok"}})},
		{At: at.Add(-time.Hour), Kind: "report", Body: body(map[string]any{"kind": "question", "text": long, "later": true})},
		{At: at, Kind: "report", Body: json.RawMessage(`not json`)},
	}
	var b strings.Builder
	WriteReports(&b, ReadReports(rows), time.UTC, "2006-01-02 15:04")
	out := b.String()
	for _, want := range []string{"reports (newest first, at most 5, each up to 4000 characters):\n",
		"- done at 2026-12-09 12:30:\n    first line\n    second line\n  evidence:\n    go test ok\n", "- question at 2026-12-09 11:30 (deferred):\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%.500s", want, out)
		}
	}
	_, cut, _ := strings.Cut(out, "(deferred):\n    ")
	cut = strings.TrimSuffix(cut, "\n")
	if strings.Contains(out, "CUT_OFF") || utf8.RuneCountInString(cut) != ReportRunes+1 || !strings.HasSuffix(cut, "…") {
		t.Fatalf("a long report was not cut at %d runes: %d", ReportRunes, utf8.RuneCountInString(cut))
	}
}
