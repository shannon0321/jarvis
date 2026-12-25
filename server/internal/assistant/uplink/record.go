package uplink

// What a supervisor Agent did about a to-do without anyone above being told (the act of a brief log entry of kind
// supervision).
const (
	ActAttach = "attach" // a member attached
	ActDetach = "detach" // a member let go
	ActMove   = "move"   // a member moved to another to-do
	// ActEscalate: the supervisor asked the conversation above (report_to_supervisor question or blocked); Change is
	// the report's preview, Why its kind.
	ActEscalate = "escalate"
)

// RecordMost bounds the supervision entries a brief keeps: the newest ones stay.
const RecordMost = 60

// Cut drops the oldest entries of log for which record is true until at most most of them are left, and keeps every
// other entry (the scope changes and the clock's marks) where it was.
func Cut[T any](log []T, record func(T) bool, most int) []T {
	over := -most
	for _, e := range log {
		if record(e) {
			over++
		}
	}
	if over <= 0 {
		return log
	}
	out := make([]T, 0, len(log)-over)
	for _, e := range log {
		if over > 0 && record(e) {
			over--
			continue
		}
		out = append(out, e)
	}
	return out
}
