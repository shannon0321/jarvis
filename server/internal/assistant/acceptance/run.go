package acceptance

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// States of a check's result.
const (
	Met    = "met"
	NotMet = "not_met"
	// Cannot means the HTTP check could not be performed.
	Cannot = "cannot"
)

// Page is what an HTTP GET answered: the status and at most MostBody bytes of the body.
type Page struct {
	Status int
	Body   []byte
}

// Channels fetches the page a check needs.
type Channels interface {
	Fetch(ctx context.Context, url string) (Page, error)
}

// Result is what one check found. Evidence never carries the body of a page.
type Result struct {
	Check
	State    string
	Evidence string
	At       time.Time
}

// Run runs every check, in order, through ch. now is the clock.
func Run(ctx context.Context, checks []Check, ch Channels, now func() time.Time) []Result {
	out := make([]Result, 0, len(checks))
	for _, c := range checks {
		if c.Kind != KindHTTP {
			continue
		}
		state, evidence := runHTTP(ctx, c, ch)
		out = append(out, Result{Check: c, State: state, Evidence: textfmt.Clip(evidence, 400), At: now().UTC()})
	}
	return out
}

func runHTTP(ctx context.Context, c Check, ch Channels) (state, evidence string) {
	spec, err := ParseHTTP(c.Arg)
	if err != nil {
		return Cannot, "http: " + err.Error()
	}
	page, err := ch.Fetch(ctx, spec.URL)
	if err != nil {
		return Cannot, fmt.Sprintf("http: %s cannot be fetched: %v", Place(spec.URL), err)
	}
	evidence = fmt.Sprintf("http: GET %s answered %d (expected %d)", Place(spec.URL), page.Status, spec.Status)
	state = Met
	if page.Status != spec.Status {
		state = NotMet
	}
	if spec.Contains != "" {
		found := bytes.Contains(page.Body, []byte(spec.Contains))
		evidence += "; required text " + map[bool]string{true: "found", false: "not found"}[found]
		if !found {
			state = NotMet
		}
	}
	return state, evidence
}

// Criterion is the verdict on one criterion: all its checks together.
type Criterion struct {
	Criterion string
	State     string // Met, NotMet or Cannot
	Evidence  string
	At        time.Time
}

// Fold gives each criterion of doneWhen that has a result its verdict: not met when any check is not met, else cannot
// when any could not be checked, else met. A criterion with no result is left out.
func Fold(doneWhen []string, results []Result) []Criterion {
	var out []Criterion
	for _, text := range doneWhen {
		v := Criterion{Criterion: text}
		var parts []string
		for _, r := range results {
			if r.Criterion != text {
				continue
			}
			parts = append(parts, r.Evidence)
			v.At = r.At
			switch {
			case v.State == "" || r.State == NotMet || r.State == Cannot && v.State == Met:
				v.State = r.State
			}
		}
		if v.State == "" {
			continue
		}
		v.Evidence = strings.Join(parts, "; ")
		out = append(out, v)
	}
	return out
}

// AllMet says every criterion of doneWhen has a declared check and every result is met: the hub may accept.
func AllMet(doneWhen []string, checks []Check, results []Result) bool {
	if !Covered(doneWhen, checks) || len(results) < len(checks) {
		return false
	}
	for _, r := range results {
		if r.State != Met {
			return false
		}
	}
	return true
}

// OpenDecision is the refusal of an acceptance while the task's supervisor Agent waits for the answer to its question.
// Accepting never answers it. asker says the caller is that supervisor; anyone else is the one to answer.
func OpenDecision(id, question string, asker bool) error {
	if asker {
		return fmt.Errorf("task %s cannot be accepted while your question (%q) is open. Its answer arrives as a message: stop now "+
			"and wait for it, then review again. Report news that needs no answer with report_to_supervisor kind progress, not as a question", id, question)
	}
	return fmt.Errorf("task %s has an open decision: its supervisor Agent asked %q, and accepting does not answer that. Answer it "+
		"with agent_send to the supervisor, or ask the owner and send them their choice; then accept again", id, question)
}

func WaitForOwner(id string) error {
	return fmt.Errorf("task %s is waiting for the owner's answer. Wait for the decision before accepting", id)
}

func WaitForReworkApproval(id string) error {
	return fmt.Errorf("task %s is waiting for a decision from the conversation above. Wait for it before accepting", id)
}

// Due says typed checks are to run for a review of doneWhen pending since since: some are declared, and by has recorded
// no result on rows, the ledger, since that review began.
func Due(doneWhen []string, checks []Check, rows []managerstore.TodoCriterion, since *time.Time, by string) bool {
	return len(Align(doneWhen, checks)) > 0 && !slices.ContainsFunc(rows, func(c managerstore.TodoCriterion) bool {
		return c.By == by && c.At != nil && since != nil && !c.At.Before(*since)
	})
}

// Record is rows, the ledger of doneWhen, with each verdict as by's reading at the time its checks ran: met, or not met
// with the reason as evidence (a check that could not be made is never met).
func Record(doneWhen []string, rows []managerstore.TodoCriterion, verdicts []Criterion, by string) []managerstore.TodoCriterion {
	rows = managerstore.AlignTodoCriteria(doneWhen, rows)
	for _, c := range verdicts {
		at, state := c.At, NotMet
		if c.State == Met {
			state = Met
		}
		rows[slices.Index(doneWhen, c.Criterion)] = managerstore.TodoCriterion{Criterion: c.Criterion, State: state, Evidence: c.Evidence, At: &at, By: by}
	}
	return rows
}
