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
		writeFixture(b, refs[i], CompactTranscriptPath, compact.String())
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

func BenchmarkWatchedNonAppendRefresh(b *testing.B) {
	const turns = 1280
	var full, compact strings.Builder
	body := strings.Repeat("synthetic command output\n", 562)
	for i := range turns {
		seq := 4 * i
		input := agyParseLine(seq, "USER_INPUT", "DONE", stamp, "Inspect the build output")
		plan := agyParseLine(seq+1, "PLANNER_RESPONSE", "DONE", stamp, "I will inspect it.")
		answer := agyParseLine(seq+3, "PLANNER_RESPONSE", "DONE", stamp, "The build passed.")
		full.WriteString(input + plan + agyParseLine(seq+2, "GENERIC", "DONE", stamp, body) + answer)
		compact.WriteString(input + plan + agyParseLine(seq+2, "GENERIC", "DONE", stamp, body[:1600]) + answer)
	}
	running := agyParseLine(4*turns, "GENERIC", "RUNNING", stamp, "Command running")
	full.WriteString(running)
	compact.WriteString(running)
	for _, change := range []string{"completion", "inputs", "overlay"} {
		b.Run(change, func(b *testing.B) {
			ref := Ref{b.TempDir(), agyTestID}
			fullPath := writeFixture(b, ref, TranscriptPath, full.String())
			compactPath := writeFixture(b, ref, CompactTranscriptPath, compact.String())
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				r := New(Dependencies{Clock: testClock{}})
				// Drive the registered watch's sequence directly so delivery timing is outside the benchmark.
				mark := &watchMark{}
				mark.changes.Store(1)
				r.watched[ref] = mark
				first := readFixture(b, r, ref)
				var sidecar string
				switch change {
				case "completion":
					done := agyParseLine(4*turns, "GENERIC", "DONE", stamp, "Command finished")
					appendFixture(b, fullPath, done)
					appendFixture(b, compactPath, done)
				case "inputs":
					if err := ref.RecordClientInput(0, ClientInput{At: nativeTime(stamp), ID: "example-input"}); err != nil {
						b.Fatal(err)
					}
					sidecar = filepath.Join(ref.Root, "brain", ref.Conversation, inputPath)
				case "overlay":
					sidecar = writeFixture(b, ref, overlayPath, fmt.Sprintf(`{"version":1,"notices":[{"at":0,"created_at":%q,"code":"mode_switched","text":"Planning"}]}`, stamp))
				}
				mark.changes.Add(1)
				runtime.GC()
				b.StartTimer()
				next, err := r.Read(ref)
				b.StopTimer()
				if err != nil || next == first || next.appendDelta.previousRevision != 0 {
					b.Fatalf("did not remap the watched conversation: %v", err)
				}
				if sidecar != "" {
					if err := os.Remove(sidecar); err != nil {
						b.Fatal(err)
					}
				} else {
					if err := os.Truncate(fullPath, int64(full.Len())); err != nil {
						b.Fatal(err)
					}
					if err := os.Truncate(compactPath, int64(compact.Len())); err != nil {
						b.Fatal(err)
					}
				}
				r.stopSweep()
			}
			b.ReportMetric(float64(full.Len()+compact.Len()), "initial-B")
		})
	}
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
