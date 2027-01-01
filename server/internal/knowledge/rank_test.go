package knowledge

import (
	"strings"
	"testing"
	"time"
)

func TestSearchChecksFreshnessAcrossUTCDaysAndPageRevisions(t *testing.T) {
	t.Parallel()
	const manual = "---\ntitle: Calibration\nentity_type: qa\nlast_confirmed: \"2026-01-01\"\n---\n" +
		"## Setup\nCheck the calibration dial.\n## Reset\nRestore calibration.\n"
	page := func(text string) preparedSearch {
		return prepareSearch([]Page{testPage(t, "knowledge/dial.md", text)})
	}
	// Both sections belong to the same page even when only one cites code.
	dates := page(manual)
	code := page(manual + "See `src/dial.go` and `resetDial`.\n")
	invalid := page(strings.Replace(manual, "2026-01-01", "unknown", 1))
	midnight := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		ranker preparedSearch
		now    time.Time
		stale  bool
	}{
		{"last valid day", dates, midnight.Add(-time.Second), false},
		{"next day", dates, midnight, true},
		{"later search", dates, midnight.AddDate(0, 1, 0), true},
		{"revised page", code, midnight, false},
		{"invalid date", invalid, midnight, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hits := tc.ranker.rank("calibration", SearchOptions{Top: 2}, tc.now).Scored
			if len(hits) != 2 || hits[0].Stale != tc.stale || hits[1].Stale != tc.stale {
				t.Fatalf("want two hits with stale=%t, got %+v", tc.stale, hits)
			}
		})
	}
}

func BenchmarkSearchPageFreshness(b *testing.B) {
	section := Section{Heading: "Calibration", Text: strings.Repeat("Check the calibration dial. ", 32)}
	p := Page{Path: "knowledge/dial.md", Metadata: Metadata{
		Title: "Calibration", EntityType: "qa", Status: "current", LastConfirmed: "2026-01-01",
	}}
	for range 12 {
		p.Sections = append(p.Sections, section)
	}
	ranker := prepareSearch([]Page{p})
	for _, days := range []int{30, 90} {
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
		b.Run(now.Format(time.DateOnly), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ranker.rank("calibration", SearchOptions{Top: 2}, now)
			}
		})
	}
}
