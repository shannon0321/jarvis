package history

import "time"

// Retry suppresses repeated pulls for one observation or a deleted conversation.
type Retry struct {
	Until    time.Time
	Revision int64
	Change   uint64
	Deleted  bool
}

func (r Retry) Blocks(now time.Time, revision int64, change uint64) bool {
	return r.Deleted || r.Revision == revision && r.Change == change && now.Before(r.Until)
}
