package inboxconsumers

import "time"

// The runner's bounds. The owner's own sends are not rate-limited.
const (
	// maxRunning is how many sends go out at once, maxRunningPerRule how many of one rule's.
	maxRunning        = 4
	maxRunningPerRule = 2
	breakerFailures   = 5
	// sendWait bounds one send; lease is longer, so a row still running past it lost its sender (a restart).
	sendWait = 2 * time.Minute
	lease    = 3 * time.Minute
	// recordWait bounds writing down how a send ended, also once the runner stops.
	recordWait = 5 * time.Second
	// tick is how often the ledger is looked at with nothing due sooner: leases that ran out, rows of another manager.
	tick = 30 * time.Second
	// maxTextRunes clips what an item holds before it goes to a conversation.
	maxTextRunes  = 16000
	maxErrorRunes = 300
)

// retryAfter is how long after its n-th attempt a send that did not go is tried again; a row out of waits has failed,
// so it is tried three times at most. An uncertain send is never tried again by itself.
var retryAfter = [...]time.Duration{time.Minute, 5 * time.Minute}
