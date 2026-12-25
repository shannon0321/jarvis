package hookengine

import (
	"sync"
	"time"
)

const (
	ReportLimit  = 10
	ReportWindow = 10 * time.Minute
)

// SignalRate counts each session's recent reports.
type SignalRate struct {
	mu   sync.Mutex
	seen map[[2]string][]time.Time
}

// allow records a report of mid/sid at now, false when it has ReportLimit within ReportWindow already.
func (r *SignalRate) Allow(mid, sid string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[[2]string][]time.Time{}
	}
	k := [2]string{mid, sid}
	kept := r.seen[k][:0]
	for _, at := range r.seen[k] {
		if now.Sub(at) < ReportWindow {
			kept = append(kept, at)
		}
	}
	if len(kept) >= ReportLimit {
		r.seen[k] = kept
		return false
	}
	r.seen[k] = append(kept, now)
	for other, list := range r.seen { // sessions that reported long ago are forgotten
		if other != k && (len(list) == 0 || now.Sub(list[len(list)-1]) >= ReportWindow) {
			delete(r.seen, other)
		}
	}
	return true
}
