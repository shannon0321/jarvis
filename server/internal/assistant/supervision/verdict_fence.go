package supervision

import (
	"strings"
	"time"
)

// VerdictTurnEvent is the work event of one verdict, question or block a supervisor Agent recorded, with the worker turn
// it speaks of (VerdictTurn.Detail). Every one is recorded, not only the mismatches: whether the runtimes name their
// turns steadily is read off the current ones, and refusing a superseded verdict waits for that.
const VerdictTurnEvent = "verdict_turn"

// What a VerdictTurn comes to.
const (
	// VerdictCurrent: the worker is in, or last ended, the turn the supervisor was told of.
	VerdictCurrent = "current"
	// VerdictSuperseded: the worker started another turn since, so the verdict speaks of one that is over.
	VerdictSuperseded = "superseded"
	// VerdictUntold: the last message to the supervisor named no worker turn (a due check), or none went since this
	// process started.
	VerdictUntold = "untold"
	// VerdictNoWorker: the task has no single active worker its node lists.
	VerdictNoWorker = "no_worker"
)

// VerdictTurn sets the worker turn a supervisor Agent was last told of beside the one its worker is in as it rules. A
// supervisor rules on what a message showed it, and its own turn takes minutes, in which the worker may be told more
// and start again. This only observes: the verdict stands whatever it comes to.
type VerdictTurn struct {
	Told    Told
	Session string // the worker's session, "" when there is no single one
	Current string // the causal coordinate (CausalTurn) of the turn it is in or last ended
	Named   bool   // its runtime names that turn; otherwise Current holds only when the stretch began
	Working bool
	Engine  string
	// Answered: the supervisor itself messaged the worker after that message, so a newer turn is likely its own doing.
	Answered bool
}

// nativeTurnID extracts the native turn ID from a causal turn key, ignoring any appended stretch suffix.
// It returns ok=false for empty keys or stretch-timestamp fallback keys without a native turn ID.
func nativeTurnID(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	id, _, _ := strings.Cut(key, stretchSep)
	if id == "" {
		return "", false
	}
	if _, err := time.Parse(time.RFC3339Nano, id); err == nil {
		return "", false
	}
	return id, true
}

func (v VerdictTurn) Outcome() string {
	switch {
	case v.Session == "":
		return VerdictNoWorker
	case v.Told.Turn == "":
		return VerdictUntold
	case v.Told.Turn == v.Current:
		return VerdictCurrent
	}
	toldID, toldOK := nativeTurnID(v.Told.Turn)
	curID, curOK := nativeTurnID(v.Current)
	if toldOK && curOK {
		if toldID == curID {
			return VerdictCurrent
		}
		return VerdictSuperseded
	}
	if toldOK != curOK || v.Current == "" {
		return VerdictUntold
	}
	return VerdictSuperseded
}

// Stale reports a verdict on a turn the worker left without the supervisor's own message.
func (v VerdictTurn) Stale() bool { return v.Outcome() == VerdictSuperseded && !v.Answered }

// Detail is the event's: todo, act (the verdict, question or blocked), by (the supervisor's session) and outcome; signal
// is the kind of the message it was last told by. A key without a value is left out.
func (v VerdictTurn) Detail(todo, by, act string) map[string]any {
	d := map[string]any{"todo": todo, "act": act, "by": by, "outcome": v.Outcome()}
	if v.Session != "" {
		d["named"], d["working"], d["answered"] = v.Named, v.Working, v.Answered
	}
	for key, value := range map[string]string{"signal": v.Told.Signal, "told": v.Told.Turn, "current": v.Current,
		"worker": v.Session, "engine": v.Engine} {
		if value != "" {
			d[key] = value
		}
	}
	return d
}
