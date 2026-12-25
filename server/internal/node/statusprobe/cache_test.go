package statusprobe

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSlowProbeIsSharedAndCallersCancelIndependently(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cache := New[string](time.Minute, time.Now)
		var starts atomic.Int32
		release := make(chan struct{})
		probe := func(ctx context.Context, key string) string {
			starts.Add(1)
			select {
			case <-ctx.Done():
				return "cancelled"
			case <-release:
				return "ready"
			}
		}
		leader, cancel := context.WithCancel(t.Context())
		first := make(chan string, 1)
		go func() { first <- cache.Get(leader, "cli", probe) }()
		synctest.Wait()
		results := make(chan string, 63)
		for range cap(results) {
			go func() { results <- cache.Get(t.Context(), "cli", probe) }()
		}
		synctest.Wait()
		if !cache.mu.TryLock() {
			t.Fatal("probe holds lock")
		}
		cache.mu.Unlock()
		before := time.Now()
		cancel()
		if <-first != "" || time.Since(before) != 0 {
			t.Fatal("cancelled caller waited for helper")
		}
		if got := cache.Get(t.Context(), "other", func(context.Context, string) string { return "other" }); got != "other" || time.Since(before) != 0 {
			t.Fatal("blocked independent probe")
		}
		close(release)
		for range cap(results) {
			if got := <-results; got != "ready" {
				t.Fatal(got)
			}
		}
		if starts.Load() != 1 {
			t.Fatalf("started %d probes", starts.Load())
		}
	})
}

func TestInvalidationAndExpiryNeverReturnOldPermission(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cache := New[string](time.Minute, time.Now)
		release := make(chan struct{})
		result := make(chan string, 1)
		go func() {
			result <- cache.Get(t.Context(), "helper", func(context.Context, string) string { <-release; return "granted" })
		}()
		synctest.Wait()
		cache.Forget()
		if <-result != "" {
			t.Fatal("invalidated answer")
		}
		var calls atomic.Int32
		fresh := func(context.Context, string) string {
			if calls.Add(1) == 1 {
				return "missing"
			}
			return "granted"
		}
		if got := cache.Get(t.Context(), "helper", fresh); got != "missing" {
			t.Fatal(got)
		}
		close(release)
		synctest.Wait()
		if got := cache.Get(t.Context(), "helper", fresh); got != "missing" {
			t.Fatal("stale grant overwrote fresh answer")
		}
		<-time.After(time.Minute)
		if got := cache.Get(t.Context(), "helper", fresh); got != "granted" || calls.Load() != 2 {
			t.Fatalf("expiry: %s %d", got, calls.Load())
		}
	})
}

func TestLastCancellationStopsProbeAndDoesNotCacheFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cache := New[string](time.Minute, time.Now)
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan struct{})
		go cache.Get(ctx, "cli", func(ctx context.Context, _ string) string { <-ctx.Done(); close(stopped); return "failed" })
		synctest.Wait()
		cancel()
		<-stopped
		synctest.Wait()
		if cache.Get(t.Context(), "cli", func(context.Context, string) string { return "ready" }) != "ready" {
			t.Fatal("cached cancellation")
		}
	})
}
