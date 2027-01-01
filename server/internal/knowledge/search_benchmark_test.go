package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

func lookupStore(b *testing.B) store {
	b.Helper()
	files := map[string]string{}
	for i := range 128 {
		slug := fmt.Sprintf("rack-%03d", i)
		body := fmt.Sprintf("Inspect the pressure gauge for rack-%03d. Use circuit%d.\n\n## Calibration\n", i, i%8) +
			strings.Repeat("Measure the valve opening and check the manometer. ", 10) +
			fmt.Sprintf("Check circuit%d for fault E%03d.", i%8, 100+i)
		files["knowledge/entities/runbooks/"+slug+".md"] = runbookPage(slug, "Rack "+slug, body)
	}
	s := newStore(b, "local", files)
	// The corpus is immutable. Avoid the fake's byte-by-byte comparison of the entire
	// checkout on every status call, while keeping the real SQLite and Markdown reads.
	s.engine.run = func(ctx context.Context, wd string, args ...string) (string, error) {
		if gitSubcommand(args) == "status" {
			return "", nil
		}
		return s.git.run(ctx, wd, args...)
	}
	return s
}

// BenchmarkConcurrentLookups measures one burst of 96 callers sharing a manager.
func BenchmarkConcurrentLookups(b *testing.B) {
	s := lookupStore(b)
	const agents = 96
	var queries, refs [agents]string
	for i := range agents {
		queries[i] = fmt.Sprintf("circuit%d calibration", i%8)
		refs[i] = fmt.Sprintf("runbook:rack-%03d", i%8)
	}
	ctx := b.Context()
	opts := SearchOptions{Top: 5}
	if _, err := s.engine.Search(ctx, queries[0], opts); err != nil {
		b.Fatal(err)
	}
	for _, kind := range []string{"Search", "ColdSearch", "Read"} {
		b.Run(kind, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				e := s.engine
				if kind == "ColdSearch" {
					e = New(Options{StateDir: s.state, Now: e.now, Git: e.run})
				}
				var wg sync.WaitGroup
				start := make(chan struct{})
				for i := range agents {
					wg.Go(func() {
						<-start
						if kind == "Read" {
							doc, err := e.Document(ctx, refs[i], "")
							if err != nil || doc.Text == "" {
								b.Errorf("read %s: %v", refs[i], err)
							}
							return
						}
						result, err := e.Search(ctx, queries[i], opts)
						if err != nil || len(result.Scored) != opts.Top {
							b.Errorf("search %s: %d hits, %v", queries[i], len(result.Scored), err)
						}
					})
				}
				close(start)
				wg.Wait()
			}
		})
	}
}

// BenchmarkLookupParity fingerprints ordered compact and scored results, plus the full
// and section reads that follow them. Compare runs without timings or store-specific refs.
func BenchmarkLookupParity(b *testing.B) {
	s := lookupStore(b)
	ctx := b.Context()
	h := sha256.New()
	out := json.NewEncoder(h)
	var recall, hits int
	for b.Loop() {
		h.Reset()
		recall, hits = 0, 0
		for i := range 128 {
			slug := fmt.Sprintf("rack-%03d", i)
			path := "knowledge/entities/runbooks/" + slug + ".md"
			queries := []string{"Rack " + slug, fmt.Sprintf("E%03d", i+100), fmt.Sprintf("circuit%d calibration", i%8),
				slug + " \u9600\u95e8\u68c0\u67e5", "absent-term", "pressure gauge"}
			for j, q := range queries {
				opts := SearchOptions{Top: 5, Debug: true, Full: i%2 == 1, Explain: i%3 == 1, NoRelated: i%5 == 1}
				switch j {
				case 2:
					opts.Top = 20
				case 3:
					opts.Domains = []string{"operations"}
				case 5:
					opts.Excluded = []string{path}
				}
				res, err := s.engine.Search(ctx, q, opts)
				if err != nil {
					b.Fatal(err)
				}
				res.Timings = nil
				if err := out.Encode([]any{res.Results, res.DebugPayload()}); err != nil {
					b.Fatal(err)
				}
				hits += len(res.Scored)
				// The title and fault code each name exactly one page.
				if j < 2 && slices.ContainsFunc(res.Scored, func(hit ScoredHit) bool { return hit.Path == path }) {
					recall++
				}
			}
			for _, heading := range []string{"", "Calibration"} {
				doc, err := s.engine.Document(ctx, "runbook:"+slug, heading)
				if err != nil || !strings.HasPrefix(doc.Ref, path+"@") {
					b.Fatalf("read %s: %s, %v", slug, doc.Ref, err)
				}
				reread, err := s.engine.Document(ctx, doc.Ref, heading)
				if err != nil || doc != reread {
					b.Fatalf("versioned read differs for %s: %v", slug, err)
				}
				doc.Ref = path
				if err := out.Encode([]any{doc, doc.NeedsUpdate}); err != nil {
					b.Fatal(err)
				}
			}
		}
	}
	b.ReportMetric(float64(recall)/256, "recall@5")
	b.Logf("%d hits, digest %x", hits, h.Sum(nil))
}
