package sysmon

import (
	"testing"
	"time"
)

func TestCacheBudgetTracksPhysicalMemoryAndBoundsOverrides(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	for _, n := range []int64{0, 16 << 30, 8<<30 + 1} {
		if got := cacheBudget(n, get); got != (CacheLimits{16, 8 << 20, 512 << 20, 128 << 20, 30 * time.Minute}) {
			t.Fatal(n, got)
		}
	}
	if got := cacheBudget(8<<30, get); got != (CacheLimits{8, 4 << 20, 128 << 20, 64 << 20, 10 * time.Minute}) {
		t.Fatal(got)
	}
	env["PERSONA_NODE_TRANSCRIPT_FILES"] = "12"
	env["PERSONA_NODE_TRANSCRIPT_WINDOW_MIB"] = "0"
	env["PERSONA_NODE_AGY_CACHE_MIB"] = "9999999999999999999999"
	env["PERSONA_NODE_AGY_IDLE_MINUTES"] = "-1"
	env["PERSONA_NODE_GENERIC_CACHE_MIB"] = "96"
	if got := cacheBudget(4<<30, get); got != (CacheLimits{12, 4 << 20, 128 << 20, 96 << 20, 10 * time.Minute}) {
		t.Fatal(got)
	}
}
