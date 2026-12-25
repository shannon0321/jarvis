package agy

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// BenchmarkSettledReaderHeap loads the same working set into one Reader for an inuse_space profile.
// Run with -benchtime=1x -memprofile=<path> so each process loads the corpus once.
func BenchmarkSettledReaderHeap(b *testing.B) {
	const sessions = 156
	var full, compact strings.Builder
	code := strings.Repeat("export const example = 'synthetic fixture';\n", 1000)
	output := strings.Repeat("PASS example assertion\n", 256)
	for i := 0; i < 60; i++ {
		seq := 4 * i
		input := agyParseLine(seq, "USER_INPUT", "DONE", stamp, "Update the example fixture")
		call := func(body string) string {
			return fmt.Sprintf(`{"step_index":%d,"type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"thinking":"Update and verify the fixture.","tool_calls":[{"name":"write_to_file","args":{"TargetFile":"fixture.ts","CodeContent":%q}}]}`+"\n", seq+1, stamp, body)
		}
		answer := agyParseLine(seq+3, "PLANNER_RESPONSE", "DONE", stamp, "The fixture is updated and its assertions pass.")
		full.WriteString(input + call(code) + agyParseLine(seq+2, "GENERIC", "DONE", stamp, output) + answer)
		compact.WriteString(input + call(code[:8<<10]) + agyParseLine(seq+2, "GENERIC", "DONE", stamp, output[:1<<10]) + answer)
	}
	root := b.TempDir()
	refs := make([]Ref, sessions)
	for i := range refs {
		refs[i] = Ref{root, fmt.Sprintf("11111111-2222-4333-8444-%012d", i)}
		writeFixture(b, refs[i], TranscriptPath, full.String())
		writeFixture(b, refs[i], compactTranscriptPath, compact.String())
	}
	// Use the same resident population even when the two builds charge different bytes.
	budget := maxGenerationBytes
	maxGenerationBytes = 1 << 30
	b.Cleanup(func() { maxGenerationBytes = budget })
	r := New(Dependencies{Clock: testClock{}})
	for b.Loop() {
		for _, ref := range refs {
			readFixture(b, r, ref)
		}
	}
	if len(r.kept()) != sessions {
		b.Fatalf("retained %d sessions, want %d", len(r.kept()), sessions)
	}
	runtime.GC()
	b.ReportMetric(float64(sessions*(full.Len()+compact.Len())), "export-B")
	// The idle sweep retains r through the test process's heap profile.
}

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
