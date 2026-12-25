package agy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func BenchmarkSingleLineAppend19MB(b *testing.B) {
	b.StopTimer()
	ref := Ref{Root: b.TempDir(), Conversation: agyTestID}
	file := filepath.Join(ref.Root, "brain", ref.Conversation, TranscriptPath)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		b.Fatal(err)
	}
	var body strings.Builder
	text := strings.Repeat("A synthetic transcript with the same approximate number of bytes. ", 52)
	for i := range 5563 {
		kind := "PLANNER_RESPONSE"
		if i%12 == 0 {
			kind = "USER_INPUT"
		}
		body.WriteString(agyParseLine(i, kind, "DONE", stamp, text))
	}
	if err := os.WriteFile(file, []byte(body.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	r := New(Dependencies{Clock: testClock{}})
	if _, err := r.Read(ref); err != nil {
		b.Fatal(err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	samples := make([]float64, 0, b.N)
	for i := range b.N {
		if _, err := f.WriteString(agyParseLine(5563+i, "PLANNER_RESPONSE", "DONE", stamp, "Synthetic append.")); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		start := time.Now()
		page, err := r.Read(ref)
		elapsed := time.Since(start)
		b.StopTimer()
		if err != nil || page.Seq() != 5564+i {
			b.Fatalf("append %d: %v", i, err)
		}
		samples = append(samples, float64(elapsed)/float64(time.Millisecond))
	}
	slices.Sort(samples)
	b.ReportMetric(samples[len(samples)/2], "p50-ms")
	b.ReportMetric(samples[(len(samples)*95+99)/100-1], "p95-ms")
	b.ReportMetric(float64(body.Len()), "initial-B")
}
