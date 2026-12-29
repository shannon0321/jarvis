package supervision

import (
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// Fingerprint is one delivered or reserved supervision signal in the deduplication history: the key of the stretch it
// reserved (empty once delivered) and, for kinds bound to their to-do, that to-do.
type Fingerprint struct {
	Quiet     string           `json:"quiet,omitempty"`
	Hash      string           `json:"hash"`
	At        time.Time        `json:"at"`
	Key       string           `json:"key,omitempty"` // the stretch reserved by this fingerprint; empty before #5732
	Permanent bool             `json:"permanent,omitempty"`
	Todo      string           `json:"todo,omitempty"`
	Delivery  *DeliveryReceipt `json:"delivery,omitempty"`
}

// QuietWorkerKey identifies a repeated answer to the same input, independently of
// native turn IDs. Unknown input, tools or an intervening wake leave the turn eligible.
func QuietWorkerKey(items []proto.Item, entry prompts.SuperviseEntry, epoch uint64, state string, review *todorecord.TaskReview) string {
	var input string
	for _, item := range items {
		if item.Wake || item.Injected != nil || item.Task != nil || item.Kind == proto.KindToolUse ||
			item.Kind == proto.KindToolResult || item.Kind == proto.KindFold || item.Queued {
			return ""
		}
		if item.Role == "user" {
			if input != "" || item.ID == "" {
				return ""
			}
			input = stableID("", item.ID, item.ClientMsgID, item.SourceFingerprint, item.TS.UTC().Format(time.RFC3339Nano), item.Text)
		}
	}
	if input == "" {
		return ""
	}
	// Use the acceptance facts rendered for this signal, excluding ledger write times.
	var reviewed time.Time
	if review != nil {
		reviewed = review.At
	}
	facts, _ := json.Marshal([]any{epoch, state, reviewed, entry.Criteria, entry.Facts})
	return stableID("", input, entry.Last, entry.Detail, string(facts))
}

// FingerprintKey is the deduplication key and hash of signal g: what it is about (its to-do and kind; for a worker's
// signal also its session and report, and the conversation a supervisor's report goes up to; for a delivery update the
// link and state its key names) and its stretch.
func FingerprintKey(g Signal) (string, string) {
	fields := []string{g.Todo, g.Kind}
	if g.Kind == "accepted" && g.ReviewedTodo != "" {
		fields = append(fields, g.ReviewedTodo)
	} else if g.Kind == "delivery_update" {
		fields = append(fields, g.Key) // the link and the state it reports: a state is told once
	} else if g.Kind != "todo_ready" && g.Kind != "parent_closeout" && g.Kind != "accepted" {
		fields = append(fields, g.Machine, g.Session, g.Report)
		if g.SupervisorUp {
			fields = append(fields, g.To)
		}
	}
	key, _ := json.Marshal(fields)
	return string(key), g.Key
}

// DedupRetention is how long the fingerprints of a closed to-do are kept. Signals about a closed to-do are raised
// only by its close (the conclusion wake), by the start's sweep for conclusion cards a crash lost, which looks back one
// hour, and by the durable outbox, whose undelivered entries retry whether or not a reservation is kept. A day past
// the close no path can raise them again, so dropping them cannot tell anything twice.
const DedupRetention = 24 * time.Hour

// PruneFingerprints drops from history the fingerprints bound to no to-do that are window old, those of to-dos
// closed retention ago, and those of to-dos that are gone, once they are retention old themselves (a to-do missing for
// a moment is not gone). todo reports a to-do's close (nil while open) and whether it exists; known false means the
// to-dos are not loaded, and then no bound fingerprint is dropped. Permanent fingerprints stay.
func PruneFingerprints(history map[string]Fingerprint, now time.Time, window, retention time.Duration, todo func(id string) (closed *time.Time, exists, known bool)) {
	for key, seen := range history {
		if seen.Permanent {
			continue
		}
		if seen.Todo == "" {
			if now.Sub(seen.At) >= window {
				delete(history, key)
			}
			continue
		}
		closed, exists, known := todo(seen.Todo)
		if known && (!exists && now.Sub(seen.At) >= retention || closed != nil && now.Sub(*closed) >= retention) {
			delete(history, key)
		}
	}
}
