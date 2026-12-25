package idlereap

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestTheIdleTTLOverrideIsReadSafely(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"": DefaultTTL, "  ": DefaultTTL, "soon": DefaultTTL, "15m": 15 * time.Minute, " 30m ": 30 * time.Minute,
		"0": 0, "off": 0, "OFF": 0, "-5m": 0, "5s": MinTTL, "2h": 2 * time.Hour,
	} {
		if got := TTL(value); got != want {
			t.Errorf("TTL(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestAStampIsIdleOnlyPastItsTTL(t *testing.T) {
	var s Stamp
	at := time.Unix(10_000, 0)
	if !s.Idle(at, time.Minute) || !s.Since().IsZero() {
		t.Fatal("a process never used is not idle")
	}
	s.Touch(at)
	s.Touch(at.Add(-time.Hour)) // a late report of an older use
	if !s.Since().Equal(at) {
		t.Fatalf("stamp moved back to %v", s.Since())
	}
	if s.Idle(at.Add(time.Minute-time.Nanosecond), time.Minute) || !s.Idle(at.Add(time.Minute), time.Minute) {
		t.Fatal("idle before or not at its TTL")
	}
	if s.Idle(at.Add(1000*time.Hour), 0) {
		t.Fatal("a TTL of 0 must never be reached")
	}
}

func TestStopAllWaitsForEveryStop(t *testing.T) {
	var stopped atomic.Int32
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		StopAll([]int{1, 2, 3}, func(int) {
			<-release // all three run at once: none returns before the channel closes
			stopped.Add(1)
		})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("StopAll returned before its stops did")
	default:
	}
	close(release)
	<-done
	if stopped.Load() != 3 {
		t.Fatalf("stopped %d of 3", stopped.Load())
	}
}
