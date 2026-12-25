package agy

import (
	"strings"
	"time"
)

// nativeTime parses the timestamps written by the Antigravity transcript
// exporter. Missing or malformed values have no event time.
func nativeTime(value string) time.Time {
	at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
	if err != nil {
		return time.Time{}
	}
	return at.UTC()
}
