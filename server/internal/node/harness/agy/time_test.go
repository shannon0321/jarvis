package agy

import (
	"testing"
	"time"
)

func TestNativeTimeNormalizesOffsetsWithoutInventingEventTime(t *testing.T) {
	t.Parallel()
	want := time.Date(2026, time.November, 29, 12, 0, 0, 123456789, time.UTC)
	for _, input := range []string{"2026-11-29T12:00:00.123456789Z", " 2026-11-29T20:00:00.123456789+08:00\r"} {
		if got := nativeTime(input); got != want {
			t.Fatalf("nativeTime(%q) = %v, want %v", input, got, want)
		}
	}
	for _, input := range []string{"", "not-a-time", "2026-11-29T20:00:00"} {
		if got := nativeTime(input); !got.IsZero() {
			t.Fatalf("nativeTime(%q) invented %v", input, got)
		}
	}
}
