package usagewindows

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func sampleAccount(at time.Time, used float64) proto.UsageAccount {
	reset := at.Add(5 * time.Hour)
	return proto.UsageAccount{
		Provider:  "agy",
		Name:      "Antigravity",
		SampledAt: at,
		Windows: []proto.UsageWindow{
			{Label: "5h", WindowMinutes: 300, UsedPercent: used, ResetsAt: &reset, Model: "Primary"},
		},
	}
}

func TestSamplerDeduplicatesInFlightAndHonorsCooldown(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	started := make(chan string, 2)
	release := make(chan struct{})
	delivered := make(chan proto.UsageAccount, 2)

	sampler := NewSampler(SamplerConfig{
		Clock:   clock,
		Timeout: time.Minute,
		Sample: func(_ context.Context, launcher string) (proto.UsageAccount, bool) {
			started <- launcher
			<-release
			return sampleAccount(clock.Now(), 15), true
		},
		OnSample: func(account proto.UsageAccount) {
			delivered <- account
		},
	})

	if !sampler.Trigger(t.Context(), "agy", 5*time.Minute) {
		t.Fatal("first trigger should start")
	}
	if launcher := <-started; launcher != "agy" {
		t.Fatalf("launcher = %q, want agy", launcher)
	}
	if sampler.Trigger(t.Context(), "agy", 0) {
		t.Fatal("trigger while in-flight should be ignored")
	}
	close(release)
	got := <-delivered
	if got.Windows[0].UsedPercent != 15 {
		t.Fatalf("delivered = %+v", got)
	}

	// Within the 5m cooldown it stays quiet, but a shorter turn interval succeeds once elapsed.
	clock.Advance(2 * time.Minute)
	if sampler.Trigger(t.Context(), "agy", 5*time.Minute) {
		t.Fatal("trigger within 5m cooldown should be skipped")
	}
	if !sampler.Trigger(t.Context(), "custom-agy", time.Minute) {
		t.Fatal("trigger after 1m interval should start")
	}
	if launcher := <-started; launcher != "custom-agy" {
		t.Fatalf("second launcher = %q, want custom-agy", launcher)
	}
	<-delivered
}

func TestSamplerDisableCancelsInFlightAndDiscardsResult(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	started := make(chan struct{})
	canceled := make(chan struct{})
	finished := make(chan struct{})
	var mu sync.Mutex
	var deliveries int

	sampler := NewSampler(SamplerConfig{
		Clock:   clock,
		Timeout: time.Minute,
		Sample: func(ctx context.Context, _ string) (proto.UsageAccount, bool) {
			close(started)
			<-ctx.Done()
			close(canceled)
			defer close(finished)
			return sampleAccount(clock.Now(), 40), true
		},
		OnSample: func(proto.UsageAccount) {
			mu.Lock()
			deliveries++
			mu.Unlock()
		},
	})

	if !sampler.Trigger(t.Context(), "", 5*time.Minute) {
		t.Fatal("expected trigger to start")
	}
	<-started
	sampler.SetEnabled(false)
	<-canceled
	<-finished

	if sampler.Trigger(t.Context(), "", 0) {
		t.Fatal("disabled sampler must not start")
	}
	mu.Lock()
	got := deliveries
	mu.Unlock()
	if got != 0 {
		t.Fatalf("disabled sampler delivered %d sample(s)", got)
	}
}

func TestSamplerSeedLastHonorsCachedCooldown(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Date(2030, 1, 1, 0, 10, 0, 0, time.UTC)}
	done := make(chan struct{}, 1)
	sampler := NewSampler(SamplerConfig{
		Clock: clock,
		Sample: func(_ context.Context, _ string) (proto.UsageAccount, bool) {
			done <- struct{}{}
			return sampleAccount(clock.Now(), 10), true
		},
	})
	sampler.SeedLast(clock.Now().Add(-2 * time.Minute))
	if sampler.Trigger(t.Context(), "", 5*time.Minute) {
		t.Fatal("seeded cooldown should block immediate trigger")
	}
	clock.Advance(3 * time.Minute)
	if !sampler.Trigger(t.Context(), "", 5*time.Minute) {
		t.Fatal("trigger should run once seeded cooldown elapses")
	}
	<-done
}

func TestSamplerStopCancelsInFlight(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	started := make(chan struct{})
	canceled := make(chan struct{})
	sampler := NewSampler(SamplerConfig{
		Clock: clock,
		Sample: func(ctx context.Context, _ string) (proto.UsageAccount, bool) {
			close(started)
			<-ctx.Done()
			close(canceled)
			return proto.UsageAccount{}, false
		},
	})
	if !sampler.Trigger(t.Context(), "", 0) {
		t.Fatal("expected trigger to start")
	}
	<-started
	sampler.Stop()
	<-canceled
}
