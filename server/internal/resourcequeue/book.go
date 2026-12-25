package resourcequeue

import "time"

func Expire(rows []Lease, now time.Time) {
	for i := range rows {
		l := &rows[i]
		if l.State == "granted" && (!now.Before(l.HeartbeatUntil) || !now.Before(l.HoldUntil)) {
			l.State = "expired"
		}
		if l.State == "queued" && !l.HeartbeatUntil.IsZero() && !now.Before(l.HeartbeatUntil) {
			l.State = "expired"
		}
		if l.State == "queued" && !now.Before(l.WaitUntil) {
			l.State = "timeout"
		}
	}
}
