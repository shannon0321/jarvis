package appserver

import "time"

const (
	retryFirst = 5 * time.Second
	retryMost  = time.Minute
	// RetrySlack lets attempts due within half a polling interval go on this poll.
	RetrySlack = retryFirst / 2
)

// RetryWait is the time after a failed native operation until its next attempt.
func RetryWait(fails int) time.Duration {
	if fails > 5 {
		return retryMost
	}
	return min(retryFirst<<max(fails-1, 0), retryMost)
}
