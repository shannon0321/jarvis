package transcript

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// inputScanProbe blocks the first armed decode until the foreground readers have been scheduled.
type inputScanProbe struct {
	armed  atomic.Bool
	full   atomic.Int64
	start  chan struct{}
	resume chan struct{}
}

func (p *inputScanProbe) DecodeLine(line []byte, dst *ClaudeLine) error {
	if bytes.Contains(line, []byte(`"uuid":"u0"`)) {
		p.full.Add(1)
	}
	if p.armed.CompareAndSwap(true, false) {
		close(p.start)
		<-p.resume
	}
	return DecodeClaudeLine(line, dst)
}

func transcriptReadBytes(b *testing.B) int64 {
	b.Helper()
	data, err := os.ReadFile("/proc/self/io")
	if err != nil {
		b.Fatal(err)
	}
	for _, field := range strings.Split(string(data), "\n") {
		if value, ok := strings.CutPrefix(field, "rchar: "); ok {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				b.Fatal(err)
			}
			return n
		}
	}
	b.Fatal("process read-byte counter is absent")
	return 0
}

func BenchmarkConcurrentTranscriptScans200MiB(b *testing.B) {
	if runtime.GOOS != "linux" {
		b.Skip("requires Linux process read counters")
	}
	path := benchTranscript(b, 200<<20)
	// The fixture ends in a partial line. Complete it before the first refresh so
	// each repetition can append a small complete record to the same file.
	appendRecord := func(record string) {
		fh, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			b.Fatal(err)
		}
		_, err = fh.WriteString(record)
		if closeErr := fh.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			b.Fatal(err)
		}
	}
	appendRecord("er\",\"content\":\"Synthetic ending\"}}\n")
	const foreground, callers = 24, 8
	for _, name := range []string{"inputs", "meta"} {
		b.Run(name, func(b *testing.B) {
			var waits []time.Duration
			var coldBytes, appendBytes, fullScans int64
			for b.Loop() {
				p := &inputScanProbe{start: make(chan struct{}), resume: make(chan struct{})}
				f := NewParsedFile(path, Sources{Claude: p})
				if _, err := f.Refresh(); err != nil {
					b.Fatal(err)
				}
				if f.base == 0 {
					b.Fatal("benchmark requires a cold window")
				}
				run := func() error {
					if name == "meta" {
						f.Meta()
						return nil
					}
					_, err := f.UserInputs(context.Background())
					return err
				}
				p.armed.Store(true)
				startBytes := transcriptReadBytes(b)
				done := make(chan error, callers)
				go func() { done <- run() }()
				<-p.start
				for range callers - 1 {
					go func() { done <- run() }()
				}
				ready := make(chan struct{}, foreground)
				latency := make(chan time.Duration, foreground)
				for range foreground {
					go func() {
						ready <- struct{}{}
						start := time.Now()
						f.mu.Lock()
						wait := time.Since(start)
						f.mu.Unlock()
						latency <- wait
					}()
				}
				for range foreground {
					<-ready
				}
				close(p.resume)
				for range callers {
					if err := <-done; err != nil {
						b.Fatal(err)
					}
				}
				for range foreground {
					waits = append(waits, <-latency)
				}
				coldBytes += transcriptReadBytes(b) - startBytes
				fullScans += p.full.Load()
				appendRecord(`{"type":"user","message":{"role":"user","content":"Appended synthetic input"}}` + "\n")
				if _, err := f.Refresh(); err != nil {
					b.Fatal(err)
				}
				startBytes = transcriptReadBytes(b)
				if err := run(); err != nil {
					b.Fatal(err)
				}
				appendBytes += transcriptReadBytes(b) - startBytes
			}
			slices.Sort(waits)
			b.ReportMetric(float64(waits[(len(waits)-1)*50/100].Nanoseconds())/1e6, "p50-lock-ms")
			b.ReportMetric(float64(waits[(len(waits)-1)*99/100].Nanoseconds())/1e6, "p99-lock-ms")
			b.ReportMetric(float64(coldBytes)/float64(b.N), "cold-read-B/op")
			b.ReportMetric(float64(appendBytes)/float64(b.N), "append-read-B/op")
			b.ReportMetric(float64(fullScans)/float64(b.N), "full-scans/op")
		})
	}
}
