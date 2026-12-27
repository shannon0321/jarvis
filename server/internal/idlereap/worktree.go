package idlereap

import "time"

const WorktreeQuietPeriod = 24 * time.Hour

// WorktreeQuiet requires a known last change and a full quiet period.
func WorktreeQuiet(now, changed time.Time) bool {
	return !changed.IsZero() && now.Sub(changed) >= WorktreeQuietPeriod
}
