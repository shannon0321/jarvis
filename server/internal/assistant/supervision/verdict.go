package supervision

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// Verdict records one task_review verb for a to-do: accept verified work,
// send it back for rework, wait for an external dependency, or close it.
type Verdict struct {
	TodoID       string                                `json:"todo_id"`
	Accept       *Accept                               `json:"accept"`
	Rework       *Rework                               `json:"rework"`
	Wait         *Wait                                 `json:"wait"`
	Close        *Close                                `json:"close"`
	Verification []assistantwire.CriterionVerification `json:"verification,omitempty"`
}

// Accept is one proof per criterion, by its number (none for a to-do without criteria), and what was done beyond the
// brief.
type Accept struct {
	Evidence []Proof  `json:"evidence"`
	AlsoDone []string `json:"also_done"`
}

// Proof is what shows criterion number Criterion met.
type Proof struct {
	Criterion int    `json:"criterion"`
	Proof     string `json:"proof"`
}

// Rework is what is still missing, written to the Agent; Member names the Agent of a to-do with several.
type Rework struct {
	Gaps            []string `json:"gaps"`
	Criteria        []int    `json:"criteria"`
	Member          string   `json:"member"`
	ApproveQuestion string   `json:"approve_question"`
}

// Wait is when the task is checked next (In or Until), what for (Note, For), and what outside it waits on: the
// Agent's own words for it (Label, Summary, Actor, Link: todorecord.Gate, never a kind the hub reads), the condition
// watch that probes it (Watch), and After, the predecessor to-dos whose completion ends it early. Source and On are
// older callers' link and kind of outside dependency (ExternalWaits); they still mark a wait outside its Agents.
type Wait struct {
	In      string   `json:"in"`
	Note    string   `json:"note"`
	For     string   `json:"for"`
	Until   string   `json:"until"`
	Label   string   `json:"label"`
	Summary string   `json:"summary"`
	Actor   string   `json:"actor"`
	Link    string   `json:"link"`
	Watch   string   `json:"watch"`
	Source  string   `json:"source"`
	On      string   `json:"on"`
	After   []string `json:"after"`
	RoomID  string   `json:"room_id"`
}

// Gate is what the wait says of the outside it waits on, each part on one line and clipped; a legacy source is its link.
func (w Wait) Gate() todorecord.Gate {
	line := func(s string, n int) string { return textfmt.Clip(textfmt.OneLine(strings.TrimSpace(s)), n) }
	return todorecord.Gate{Label: line(w.Label, 24), Summary: line(w.Summary, 200), Actor: line(w.Actor, 80),
		Link: line(cmp.Or(w.Link, w.Source), 500), Watch: line(w.Watch, 80), RoomID: w.RoomID}
}

// Close ends the task undone: it cannot be done, or is not wanted.
type Close struct {
	Outcome string `json:"outcome"`
	Why     string `json:"why"`
}

// The outcomes of a close.
const (
	CloseCannot   = "cannot"
	CloseUnwanted = "unwanted"
)

const verbsRule = "task_review takes todo_id and exactly one of accept, rework, wait or close"

type optionalTime struct{ time.Time }

func (t *optionalTime) UnmarshalJSON(raw []byte) error {
	var value string
	if json.Unmarshal(raw, &value) == nil && strings.TrimSpace(value) == "" {
		return nil
	}
	return t.Time.UnmarshalJSON(raw)
}

// ReadVerdict decodes task_review's arguments as its schema has them. Anything else is refused, naming the verbs, and
// a verb missing a part names every part missing at once.
func ReadVerdict(args json.RawMessage) (Verdict, error) {
	var v Verdict
	input := struct {
		*Verdict
		Verification []struct {
			assistantwire.CriterionVerification
			VerifiedAt optionalTime `json:"verified_at"`
		} `json:"verification"`
	}{Verdict: &v}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return Verdict{}, fmt.Errorf("%s (%v)", verbsRule, err)
	}
	if input.Verification != nil {
		v.Verification = make([]assistantwire.CriterionVerification, len(input.Verification))
		for i, observed := range input.Verification {
			observed.CriterionVerification.VerifiedAt = observed.VerifiedAt.Time
			v.Verification[i] = observed.CriterionVerification
		}
	}
	if v.TodoID = strings.TrimSpace(v.TodoID); v.TodoID == "" {
		return Verdict{}, errors.New(verbsRule + ": todo_id is missing")
	}
	v.dropStubs()
	verbs := 0
	for _, given := range []bool{v.Accept != nil, v.Rework != nil, v.Wait != nil, v.Close != nil} {
		if given {
			verbs++
		}
	}
	if len(v.Verification) > 6 || len(v.Verification) > 0 && verbs > 0 && v.Accept == nil {
		return Verdict{}, errors.New("task_review verification accepts up to six observations, alone or with accept")
	}
	if verbs != 1 && (verbs != 0 || len(v.Verification) == 0) {
		return Verdict{}, fmt.Errorf("%s; this call gives %d", verbsRule, verbs)
	}
	var missing []string
	switch {
	case v.Accept != nil: // its proofs cover the current criteria (checked once the to-do is read); none has none
		for i, p := range v.Accept.Evidence {
			if p.Criterion < 1 || strings.TrimSpace(p.Proof) == "" {
				missing = append(missing, fmt.Sprintf("accept.evidence[%d] (a criterion number from 1 and its proof)", i))
			}
		}
		v.Accept.AlsoDone = nonBlank(v.Accept.AlsoDone)
	case v.Rework != nil:
		v.Rework.Gaps, v.Rework.Member = nonBlank(v.Rework.Gaps), strings.TrimSpace(v.Rework.Member)
		v.Rework.ApproveQuestion = strings.TrimSpace(v.Rework.ApproveQuestion)
		if len(v.Rework.ApproveQuestion) > 200 {
			missing = append(missing, "rework.approve_question (the current question key)")
		}
		if len(v.Rework.Gaps) == 0 {
			missing = append(missing, "rework.gaps (what is still missing, written to the Agent)")
		}
		if len(v.Rework.Criteria) > 6 || slices.ContainsFunc(v.Rework.Criteria, func(n int) bool { return n < 1 }) {
			missing = append(missing, "rework.criteria (up to six criterion numbers from 1)")
		}
		slices.Sort(v.Rework.Criteria)
		v.Rework.Criteria = slices.Compact(v.Rework.Criteria)
	case v.Wait != nil:
		w := v.Wait
		w.For, w.Until, w.Source, w.On = strings.TrimSpace(w.For), strings.TrimSpace(w.Until), strings.TrimSpace(w.Source), strings.TrimSpace(w.On)
		if w.After = nonBlank(w.After); len(w.After) > 0 && w.On == "" {
			w.On = WaitPredecessor
		}
		if w.On != "" && !slices.Contains(ExternalWaits, w.On) {
			missing = append(missing, "wait.on (one of "+strings.Join(ExternalWaits, ", ")+", or omitted)")
		} else if len(w.After) > 0 && w.On != WaitPredecessor {
			missing = append(missing, "wait.on (predecessor, or omitted, with wait.after)")
		}
		if len(w.After) > 6 {
			missing = append(missing, "wait.after (up to six predecessor todo_ids)")
		}
		if w.RoomID = strings.TrimSpace(w.RoomID); w.RoomID != "" && len(w.After) != 0 {
			missing = append(missing, "only one of wait.room_id and wait.after")
		}
		if strings.TrimSpace(w.In) != "" {
			break
		}
		if w.For == "" && strings.TrimSpace(w.Summary) == "" {
			missing = append(missing, "wait.for (what or whom it waits for)")
		}
		if w.Until == "" {
			missing = append(missing, "wait.until (3d, 36h or an RFC 3339 time)")
		}
	case v.Close != nil:
		c := v.Close
		c.Outcome, c.Why = strings.TrimSpace(c.Outcome), strings.TrimSpace(c.Why)
		if c.Outcome != CloseCannot && c.Outcome != CloseUnwanted {
			missing = append(missing, "close.outcome (cannot or unwanted)")
		}
		if c.Why == "" {
			missing = append(missing, "close.why (one sentence)")
		}
	}
	if len(missing) > 0 {
		return Verdict{}, fmt.Errorf("task_review is refused. Missing: %s", strings.Join(missing, "; "))
	}
	return v, nil
}

// dropStubs leaves out the empty branches a model that fills every schema property sends beside the one it means:
// when exactly one branch says something, the blank others are no verbs. Two branches that each say something stay a
// conflict, and so do several blank ones, since none of them shows which was meant; a bare accept: {} alone stands.
func (v *Verdict) dropStubs() {
	accept := v.Accept != nil && (len(v.Verification) > 0 || len(nonBlank(v.Accept.AlsoDone)) > 0 ||
		slices.ContainsFunc(v.Accept.Evidence, func(p Proof) bool { return p.Criterion != 0 || !blank(p.Proof) }))
	rework := v.Rework != nil && (len(nonBlank(v.Rework.Gaps)) > 0 || len(v.Rework.Criteria) > 0 || !blank(v.Rework.Member, v.Rework.ApproveQuestion))
	wait := v.Wait != nil && (len(nonBlank(v.Wait.After)) > 0 || !blank(v.Wait.In, v.Wait.Note, v.Wait.For, v.Wait.Until,
		v.Wait.Label, v.Wait.Summary, v.Wait.Actor, v.Wait.Link, v.Wait.Watch, v.Wait.Source, v.Wait.On, v.Wait.RoomID))
	closing := v.Close != nil && !blank(v.Close.Why) // outcome is an enum: models that fill every property pick one
	said := 0
	for _, is := range []bool{accept, rework, wait, closing} {
		if is {
			said++
		}
	}
	if said != 1 {
		return
	}
	if !accept {
		v.Accept = nil
	}
	if !rework {
		v.Rework = nil
	}
	if !wait {
		v.Wait = nil
	}
	if !closing {
		v.Close = nil
	}
}

// blank reports that every one of the strings is empty or spaces.
func blank(list ...string) bool { return len(nonBlank(list)) == 0 }

// Note is the rework's gaps as its Agent reads them: one per line.
func (r Rework) Note() string {
	if len(r.Gaps) == 1 {
		return r.Gaps[0]
	}
	return "- " + strings.Join(r.Gaps, "\n- ")
}

// ReachesOwner: the review sends the owner a card, an acceptance or the end of what cannot be done; closing a
// plan only takes its card down.
func (v Verdict) ReachesOwner() bool {
	if strings.HasPrefix(v.TodoID, "plan_") {
		return false
	}
	return v.Accept != nil || v.Close != nil && v.Close.Outcome == CloseCannot
}

func nonBlank(list []string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
