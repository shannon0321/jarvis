package prefixobs

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestPrefixSamplesKeepContentLocalAcrossHarnesses(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"agy", "codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			now := time.Unix(1, 0)
			r := New(func() time.Time { return now }, log.New(&buf, "", 0).Printf)
			s := &proto.Session{SessionID: "private-session", Agent: agent, StartedByPersona: true, Model: "private-model", LastText: "private-message",
				Facets: &proto.SessionFacets{ContextTelemetry: &proto.ContextTelemetry{InputTokens: proto.Int64(970)}}}
			r.Session(s)
			s.LastText = "private-reply"
			r.Session(s)
			s.Facets.ContextTelemetry.InputTokens = proto.Int64(980)
			r.Session(s)
			now = now.Add(time.Minute)
			s.Effort = "private-effort"
			s.Facets.ContextTelemetry.CachedInputTokens = proto.Int64(0)
			r.Session(s)
			now = now.Add(6 * time.Minute)
			s.SourceThreadID = "private-history"
			s.Facets.ContextTelemetry.CachedInputTokens = proto.Int64(400)
			r.Session(s)
			r.Rules("private-dir", "private-rules", "", "", "")
			r.Rules("private-dir", "private-other", "", "", "")
			r.Recovery(s.SessionID, "private-checkpoint", 123)
			r.Recovery(s.SessionID, "private-checkpoint", 123)
			r.Recovery(s.SessionID, "private-next", 125)
			r.Request(s.SessionID, s.Model, "private-request", *s.Facets.ContextTelemetry)
			now = now.Add(time.Hour)
			r.Request(s.SessionID, "private-switch", "private-request", proto.ContextTelemetry{})
			got := buf.String()
			for _, want := range []string{
				"prefix snapshot model_changed=true history_changed=false gap=1m_5m input_tokens=980 cache_read_tokens=0",
				"model_changed=false history_changed=true gap=5m_1h input_tokens=980 cache_read_tokens=400",
				"rules_changed=true", "history_changed=true recovery_bytes=125 gap=lt_1m", "model_changed=true gap=ge_1h input_tokens=unknown",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in %s", want, got)
				}
			}
			if strings.Contains(got, "private") || strings.Count(got, "prefix snapshot") != 2 || strings.Count(got, "prefix recovery") != 2 {
				t.Fatal(got)
			}
		})
	}
}

// A node samples every session it has again after each reload. None of them has changed, so a first sample is only kept
// for the next one to be compared with.
func TestASessionSeenForTheFirstTimeLogsNothing(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	r := New(time.Now, log.New(&buf, "", 0).Printf)
	sessions := make([]proto.Session, 100)
	for i := range sessions {
		sessions[i] = proto.Session{SessionID: fmt.Sprint(i), StartedByPersona: true, Model: "one", Facets: &proto.SessionFacets{}}
	}
	sample := func() (lines int) {
		buf.Reset()
		for i := range sessions {
			r.Session(&sessions[i])
		}
		return strings.Count(buf.String(), "\n")
	}
	if n := sample(); n != 0 {
		t.Fatalf("%d sessions seen for the first time wrote %d lines, want none", len(sessions), n)
	}
	sessions[7].Model, sessions[8].SourceThreadID = "two", "another thread"
	if n := sample(); n != 2 || !strings.Contains(buf.String(), "model_changed=true history_changed=false") ||
		!strings.Contains(buf.String(), "model_changed=false history_changed=true") {
		t.Fatalf("two sessions changed: %d lines, want one for each\n%s", n, buf.String())
	}
}

func TestPrefixBaselinesAreKeyedBoundedAndSafeUnderConcurrentDelivery(t *testing.T) {
	t.Parallel()
	r := New(time.Now, func(string, ...any) {})
	if r.sum("a", "bc") == r.sum("ab", "c") || r.sum("a") == New(time.Now, nil).sum("a") {
		t.Fatal("digest was ambiguous or reused across observers")
	}
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for j := range capacity/4 + 1 {
				r.Recovery(fmt.Sprintf("%d-%d", i, j), "checkpoint", 128)
			}
		})
	}
	wg.Wait()
	if len(r.last) != capacity || len(r.order) != capacity {
		t.Fatalf("retention: %d / %d", len(r.last), len(r.order))
	}
}

func TestPrefixUnknownCountersAreNotColdReads(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	r := New(time.Now, log.New(&buf, "", 0).Printf)
	s := proto.Session{SessionID: "sample", StartedByPersona: true, Facets: &proto.SessionFacets{Context: &proto.ContextMeter{
		Source: proto.ContextSourceEstimated, Used: 250, InputTokens: proto.Int64(250), CacheReadTokens: proto.Int64(0),
	}}}
	r.Session(&s)
	s.SourceThreadID = "estimated-history"
	r.Session(&s)
	s.Facets.Context.Source = proto.ContextSourceReported
	s.SourceThreadID = "reported-history"
	r.Session(&s)
	if got := buf.String(); !strings.Contains(got, "input_tokens=unknown cache_read_tokens=unknown") || !strings.Contains(got, "input_tokens=250 cache_read_tokens=0") {
		t.Fatal(got)
	}
}
