package resourcequeue

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestV1QueueAndResult(t *testing.T) {
	raw, err := os.ReadFile("testdata/queue-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	q, err := ParseQueue(raw)
	if err != nil {
		t.Fatal(err)
	}
	if q.Slots != 3 || len(q.Running) != 3 || len(q.Waiting) != 5 || q.Waiting[0].DuplicateOf != "t1" {
		t.Fatalf("bad queue: %+v", q)
	}
	for _, s := range []string{`{"v":2}`, `{"v":1,"slots":3}`, `{"v":1,"slots":3,"now":"bad","running":[],"waiting":[]}`} {
		if _, err := ParseQueue([]byte(s)); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
	o, err := ParseResult([]byte(`{"v":1,"exit":0,"run":"example-run","finished_at":"2026-11-22T10:00:00Z"}`))
	if err != nil || o.Exit != 0 {
		t.Fatalf("result: %+v %v", o, err)
	}
	if _, err := ParseResult([]byte(`{"v":1,"run":"example-run","finished_at":"2026-11-22T10:00:00Z"}`)); err == nil {
		t.Fatal("missing exit interpreted as success")
	}
	if o, err := ParseResult([]byte(`null`)); err != nil || o != nil {
		t.Fatalf("missing result: %v %v", o, err)
	}
}
func TestRunnerUnavailableAndLegacyFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := filepath.Join(dir, "ssh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 255\n"), 0700); err != nil {
		t.Fatal(err)
	}
	snap, err := ReadQueue(context.Background(), Mirror{Target: "runner.example.com"})
	if err == nil || !snap.Unknown || !snap.ObservedAt.IsZero() {
		t.Fatalf("unreachable: %+v %v", snap, err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncase \"$*\" in *--json*) exit 64;; esac\necho 'running: ticket-1'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	snap, err = ReadQueue(context.Background(), Mirror{Target: "runner.example.com"})
	if err != nil || !snap.Unknown || snap.Queue != nil || !strings.Contains(snap.Raw, "ticket-1") {
		t.Fatalf("legacy: %+v %v", snap, err)
	}
}

func TestV1LegacyEmptyFieldsRetainIndependentEntries(t *testing.T) {
	raw, err := os.ReadFile("testdata/queue-v1-legacy.json")
	if err != nil {
		t.Fatal(err)
	}
	queue, err := ParseQueue(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(queue.Running) != 3 || queue.Running[0].Ticket != "" || queue.Running[1].Commit != "" || queue.Running[1].Tag != "" {
		t.Fatal(queue)
	}
	if queue.Waiting[0].DuplicateOf != "example-build-one" {
		t.Fatal(queue.Waiting)
	}
	if queue.Running[1].DuplicateOf != "" || queue.Running[2].DuplicateOf != "" || queue.Waiting[1].DuplicateOf != "" {
		t.Fatal("empty commits were coalesced")
	}
	if queue.Running[1].Identity() == queue.Running[2].Identity() {
		t.Fatal("legacy entries lost their identity")
	}
	outcome, err := ParseResult([]byte(`{"v":1,"project":"example","commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","groups":["web"],"exit":null,"run":"","finished_at":"","tag":""}`))
	if err != nil || outcome != nil {
		t.Fatalf("no-result response: %+v %v", outcome, err)
	}
}

func TestExpireEndsLeasesPastTheirTimes(t *testing.T) {
	now := time.Now()
	rows := []Lease{
		{ID: "held", State: "granted", HeartbeatUntil: now.Add(-time.Second), HoldUntil: now.Add(time.Hour)},
		{ID: "dead", State: "queued", HeartbeatUntil: now.Add(-time.Second), WaitUntil: now.Add(time.Hour)},
		{ID: "late", State: "queued", WaitUntil: now},
		{ID: "live", State: "granted", HeartbeatUntil: now.Add(time.Minute), HoldUntil: now.Add(time.Hour)},
	}
	Expire(rows, now)
	for i, want := range []string{"expired", "expired", "timeout", "granted"} {
		if rows[i].State != want {
			t.Errorf("%s is %s, want %s", rows[i].ID, rows[i].State, want)
		}
	}
}

func TestLegacyRunIdentitySurvivesAnEmptyRunningTicket(t *testing.T) {
	waiting := Job{Ticket: "000000000034", Run: "example-legacy-run", Position: 1}
	running := Job{Ticket: "", Run: "example-legacy-run", Slot: 1}
	if waiting.Identity() != running.Identity() {
		t.Fatal("legacy queue-to-slot transition lost its result identity")
	}
}
