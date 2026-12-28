package supervision

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// ---- what a supervision came to ----
//
// Reviews and replies can come in ordinary turns. Each gets its own entry, together with what called for it
// when it came in a supervision run. A run with neither is told by its recorded effect.

// LogInput is what the log of a to-do's supervision is read from.
type LogInput struct {
	State      string
	DoneWhen   []string
	Reviews    []TaskReview
	Answers    []WorkerAnswer
	Runs       []Run
	Escalation *Escalation
	// Looked is the latest wait on an Agent that was at work, which is no review; nil when the latest ruling is another.
	Looked *Looked
	Closed bool // the to-do is
	// Agent reports whether ref (machine/session) is a supervisor Agent of the to-do; any other supervisor is a conversation.
	Agent func(ref string) bool
	// Conversation resolves the identity of a Persona conversation by ID.
	Conversation func(id string) *assistantwire.TodoConversationRef
}

// Looked is a look at a time, as the ledger has it: who took it need not have been in a run about the to-do.
type Looked struct {
	todorecord.Look
	At time.Time
	By string // the supervisor
}

const logLine = 300 // characters of what a verdict says

// ReadLog works out the verdicts of a supervision, newest first, and the one that stands.
func ReadLog(in LogInput) assistantwire.TodoSupervisionLog {
	log := make([]assistantwire.TodoVerdict, 0, len(in.Answers)+len(in.Reviews)+len(in.Runs))
	for _, a := range in.Answers {
		log = append(log, in.ran(Run{At: a.At, Actor: a.By, Summary: a.RunSummary, Signals: []string{"worker_input"}}))
	}
	from := map[int]int{} // the entry of each review
	for i, r := range in.Reviews {
		if v, ok := in.reviewed(r); ok {
			from[i] = len(log)
			log = append(log, v)
		}
	}
	for _, run := range in.Runs {
		gave := false
		for i, r := range in.Reviews {
			if at, ok := from[i]; ok && givenBy(run, r.Reviewer, r.At) {
				gave, log[at].Signals = true, MergeSignals(log[at].Signals, run.Signals)
			}
		}
		for i, a := range in.Answers {
			if givenBy(run, a.By, a.At) {
				log[i].Signals = MergeSignals(log[i].Signals, run.Signals)
				if run.Look != nil {
					log[i].Until = run.Look.Until
				}
				gave = true
			}
		}
		if !gave {
			log = append(log, in.ran(run))
		}
	}
	if l := in.Looked; l != nil && !slices.ContainsFunc(in.Reviews, func(r TaskReview) bool { return r.At.Equal(l.At) }) &&
		!slices.ContainsFunc(in.Runs, func(run Run) bool { return run.Look != nil && during(run, l.At) }) {
		log = append(log, assistantwire.TodoVerdict{At: l.At, Kind: assistantwire.TodoVerdictKindHeartbeat, By: in.by(l.By), Says: sentence(l.Says), Until: l.Until})
	}
	slices.SortStableFunc(log, func(a, b assistantwire.TodoVerdict) int { return b.At.Compare(a.At) })
	return assistantwire.TodoSupervisionLog{Verdict: in.standing(log), Log: log}
}

// Given in this supervision run by the supervisor that ran it.
func givenBy(run Run, by string, at time.Time) bool {
	_, conversation, _ := strings.Cut(run.Actor, "/")
	return by != "" && (run.Actor == "" || by == run.Actor || by == conversation) && during(run, at)
}

func during(run Run, at time.Time) bool {
	return !at.Before(run.At) && at.Before(run.At.Add(time.Duration(run.DurationMs+1)*time.Millisecond))
}

// by reads a supervisor from a turn, which can record either kind of supervisor as machine/session.
func (in LogInput) by(ref string) assistantwire.TodoActor {
	if run := runRef(ref); run != nil {
		if in.Agent != nil && in.Agent(ref) {
			return assistantwire.TodoActor{Kind: assistantwire.TodoActorKindRun, Run: run}
		}
		ref = run.SessionID
	}
	return in.persona(ref)
}

func (in LogInput) persona(id string) assistantwire.TodoActor {
	actor := assistantwire.TodoActor{Kind: assistantwire.TodoActorKindPersona}
	if in.Conversation != nil {
		actor.Conversation = in.Conversation(id)
	}
	return actor
}

// reviewer reads a review or an escalation, whose Agent references include the computer.
func (in LogInput) reviewer(ref string) assistantwire.TodoActor {
	if run := runRef(ref); run != nil {
		return assistantwire.TodoActor{Kind: assistantwire.TodoActorKindRun, Run: run}
	}
	return in.persona(ref)
}

// reviewed is review r as a verdict; false for a review state that concludes nothing.
func (in LogInput) reviewed(r TaskReview) (assistantwire.TodoVerdict, bool) {
	v := assistantwire.TodoVerdict{At: r.At}
	if r.By == "hub" || r.By == "judge" {
		v.By.Kind = assistantwire.TodoActorKindHub
	} else {
		v.By = in.reviewer(r.Reviewer)
	}
	switch r.Verdict {
	case MainCloseout, "accepted":
		v.Kind, v.Final, v.Says = assistantwire.TodoVerdictKindVerified, r.Verdict == "accepted", sentence(r.Note)
	case "rework":
		v.Kind, v.Round = assistantwire.TodoVerdictKindRework, r.Round
		points := gapsOf(r.Note)
		if v.Says = points[0]; len(points) > 1 {
			v.Points = points
		}
	case "parked":
		v.Kind, v.Says, v.Until = assistantwire.TodoVerdictKindWaiting, sentence(r.Reason), r.Until
		if g := r.Gate; g != nil {
			v.On, v.Link = cmp.Or(g.Actor, g.Label), g.Link
		}
	case "cancelled":
		v.Kind, v.Says = assistantwire.TodoVerdictKindClosed, sentence(cmp.Or(r.Note, r.Reason))
	case "needs_user":
		v.Kind, v.Says = assistantwire.TodoVerdictKindEscalated, sentence(cmp.Or(r.Reason, r.Note))
	default:
		return v, false
	}
	for _, c := range r.Checks {
		if n := slices.Index(in.DoneWhen, c.Criterion) + 1; n > 0 && c.Met == (r.Verdict != "rework") {
			v.Criteria = append(v.Criteria, n)
		}
	}
	return v, true
}

// ran is a run that gave no review the ledger still holds, by the effect it was recorded with.
func (in LogInput) ran(run Run) assistantwire.TodoVerdict {
	v := assistantwire.TodoVerdict{At: run.At, Signals: run.Signals, By: in.by(run.Actor)}
	did, says := run.Summary, sentence(run.Summary.Detail)
	switch did.Action {
	case MainCloseout, "accepted":
		v.Kind, v.Final, v.Says = assistantwire.TodoVerdictKindVerified, did.Action == "accepted", says
	case "rework":
		v.Kind, v.Says = assistantwire.TodoVerdictKindRework, gapsOf(did.Detail)[0]
	case "cancelled":
		v.Kind, v.Says = assistantwire.TodoVerdictKindClosed, says
	case EffectQuestion, "blocked", "needs_user":
		v.Kind, v.Says = assistantwire.TodoVerdictKindEscalated, says
	case EffectScheduledCheck, "parked":
		if v.Kind, v.Says = assistantwire.TodoVerdictKindWaiting, says; did.To != "" || says == "" {
			v.Kind = assistantwire.TodoVerdictKindSteer // a message to the worker, and when to look at it again
		}
	case EffectWorkerMessage:
		v.Kind = assistantwire.TodoVerdictKindSteer
		if did.To != "" { // legacy runs without a recipient kept the raw instruction here
			v.Says = says
		}
	default:
		v.Kind = assistantwire.TodoVerdictKindHeartbeat
	}
	if v.Kind == assistantwire.TodoVerdictKindSteer {
		v.To = runRef(did.To)
	}
	if l := run.Look; l != nil && (v.Says == "" || v.Kind == assistantwire.TodoVerdictKindSteer) {
		v.Until = l.Until
		if did.Action != EffectWorkerMessage || v.Says == "" {
			v.Says = cmp.Or(sentence(l.Says), v.Says)
		}
	}
	return v
}

// standing is the verdict of log the to-do rests on now: an open question first, then what its state says it is in. Work
// handed in since has none. While it simply goes on, it is the last thing the supervisor did or said of it; a wait or a
// question that is over says nothing any more, nor does what was before it.
func (in LogInput) standing(log []assistantwire.TodoVerdict) *assistantwire.TodoVerdict {
	if e := in.Escalation; e != nil {
		v := assistantwire.TodoVerdict{At: e.At, Kind: assistantwire.TodoVerdictKindEscalated, Says: sentence(e.Text),
			By: in.reviewer(e.From)}
		return &v
	}
	if in.State != "" {
		kind := map[string]string{MainCloseout: assistantwire.TodoVerdictKindVerified, "accepted": assistantwire.TodoVerdictKindVerified,
			"rework": assistantwire.TodoVerdictKindRework, "parked": assistantwire.TodoVerdictKindWaiting, "cancelled": assistantwire.TodoVerdictKindClosed}[in.State]
		for i, v := range log {
			switch v.Kind {
			case kind:
				return &log[i]
			case assistantwire.TodoVerdictKindVerified, assistantwire.TodoVerdictKindClosed: // opened again since: what came before it was met
				return nil
			}
		}
		return nil
	}
	if in.Closed { // whoever closed it gave no verdict, and nobody looks at it again
		return nil
	}
	for i, v := range log {
		switch {
		case v.Kind == assistantwire.TodoVerdictKindSteer, v.Kind == assistantwire.TodoVerdictKindHeartbeat && v.Says != "":
			return &log[i]
		case v.Kind != assistantwire.TodoVerdictKindHeartbeat:
			return nil
		}
	}
	return nil
}

func sentence(s string) string { return textfmt.Clip(textfmt.OneLine(s), logLine) }

// gapsOf are the gaps of a rework's note as Rework.Note wrote them, at least one.
func gapsOf(note string) []string {
	var out []string
	for line := range strings.SplitSeq(strings.TrimSpace(note), "\n") {
		if gap, listed := strings.CutPrefix(line, "- "); listed {
			out = append(out, gap)
		} else if len(out) > 0 {
			out[len(out)-1] += " " + line
		} else {
			return []string{sentence(note)}
		}
	}
	for i := range out {
		out[i] = sentence(out[i])
	}
	return out
}

func runRef(ref string) *assistantwire.TodoRunRef {
	machine, session, ok := strings.Cut(ref, "/")
	if !ok || machine == "" || session == "" {
		return nil
	}
	return &assistantwire.TodoRunRef{MachineID: machine, SessionID: session}
}
