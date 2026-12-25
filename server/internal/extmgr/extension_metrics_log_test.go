package extmgr

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extension/host"
)

// What an extension logs is kept and shown without the credentials in it, the hub's own token among them.
func TestExtensionLogHidesCredentials(t *testing.T) {
	m, _ := testMetrics(time.Now())
	m.redact = func(l string) string { return strings.ReplaceAll(l, "hub-token", "***") }
	s := m.of("demo")
	s.Log(host.LogProgram, "GET /x?token=abcdef with hub-token --password hunter2")
	if lines, _ := s.Lines(-1, "", 0); len(lines) != 1 || lines[0].Text != "GET /x?token=*** with *** --password ***" {
		t.Fatalf("lines: %v", lines)
	}
}

// Redaction runs before the stats lock is taken: a line being redacted holds up neither the counts nor the readers.
func TestExtensionLogRedactsOutsideTheLock(t *testing.T) {
	m, _ := testMetrics(time.Now())
	entered, release := make(chan struct{}), make(chan struct{})
	m.redact = func(l string) string {
		if strings.Contains(l, "slow") {
			entered <- struct{}{}
			<-release
		}
		return l
	}
	s := m.of("demo")
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Log(host.LogProgram, "a slow line")
		s.Run(host.RunExit, "a slow exit")
	}()
	for _, what := range []string{"log line", "exit reason"} {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: redaction did not start", what)
		}
		counted := make(chan struct{})
		go func() {
			defer close(counted)
			s.Count("tick", 1)
			s.Lines(-1, "", 0)
		}()
		select {
		case <-counted:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: Count and Lines waited for the redaction", what)
		}
		release <- struct{}{}
	}
	<-done
	if lines, _ := s.Lines(-1, "", 0); len(lines) != 1 || lines[0].Text != "a slow line" {
		t.Fatalf("lines: %v", lines)
	}
}

func BenchmarkStatsLog(b *testing.B) {
	m, _ := testMetrics(time.Now())
	s := m.of("demo")
	b.ReportAllocs()
	for b.Loop() {
		s.Log(host.LogProgram, "INFO connector synced 42 messages from inbox in 315ms, cursor moved to 18734 (page 4)")
	}
}
