package idlereap

import (
	"testing"
	"time"
)

func TestWorktreeQuiet(t *testing.T) {
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		change time.Time
		quiet  bool
	}{
		{"unknown", time.Time{}, false},
		{"future", now.Add(time.Second), false},
		{"recent", now.Add(-24*time.Hour + time.Nanosecond), false},
		{"one day", now.Add(-24 * time.Hour), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := WorktreeQuiet(now, tc.change); got != tc.quiet {
				t.Fatalf("WorktreeQuiet = %v, want %v", got, tc.quiet)
			}
		})
	}
}
