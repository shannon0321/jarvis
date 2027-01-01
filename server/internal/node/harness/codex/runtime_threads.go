package codex

import "time"

// PreferThreadClaim: of two sessions naming one Codex thread, a (last used at) is the one the thread is listed as.
func PreferThreadClaim(session string, live bool, at time.Time, previous string, previousLive bool, bt time.Time) bool {
	if live != previousLive {
		return live
	}
	if !at.Equal(bt) {
		return at.After(bt)
	}
	return session < previous
}
