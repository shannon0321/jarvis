package supervision

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const MainCloseout = todorecord.MainCloseout

type Closeout = todorecord.Closeout

func NewCloseout(supervisor string, spec int, pr string, extra []string) *Closeout {
	c := &Closeout{Supervisor: supervisor, SpecRev: spec, PR: pr}
	for _, item := range extra[:min(6, len(extra))] {
		c.AlsoDone = append(c.AlsoDone, textfmt.Clip(textfmt.OneLine(item), 200))
	}
	return c
}

func CloseoutSignal(id string, r TaskReview) Signal {
	return CloseoutSignalFor(id, r, "")
}

// CloseoutSignalFor returns the Main closeout signal for to-do id and review r scoped to target (the Main
// conversation that should close it). Using one shared key formula across submit, watch, handover and digest ensures
// a replaced Main never duplicates or drops the closeout on the successor Main.
func CloseoutSignalFor(id string, r TaskReview, target string) Signal {
	key := MainCloseout + "@" + r.At.UTC().Format(time.RFC3339Nano)
	if target != "" {
		key += "@" + target
	}
	return Signal{Todo: id, Kind: MainCloseout, SupervisorUp: true, To: target, At: r.At, Key: key}
}

// CloseoutEntry renders the immutable evidence the reviewer submitted, independent of later worker reports, and what
// Main's acceptance must send for each fresh_required criterion (fresh).
func CloseoutEntry(c Closeout, id, title, link string, r TaskReview, observations []assistantwire.CriterionEvidence,
	fresh []prompts.SuperviseFresh) prompts.SuperviseEntry {
	e := prompts.SuperviseEntry{ID: id, Title: title, Link: link, Kind: MainCloseout, Detail: r.Note, Fresh: fresh}
	number := map[string]string{}
	for i, check := range r.Checks {
		number[check.Criterion] = fmt.Sprintf("#%d", i+1) // as the message numbers them
		e.Criteria = append(e.Criteria, prompts.SuperviseCriterion{Text: check.Criterion, State: "met", Evidence: check.Evidence, By: cmp.Or(r.By, "supervisor")})
	}
	for _, observation := range observations {
		e.Evidence = append(e.Evidence, fmt.Sprintf("%s [%s] %s", cmp.Or(number[observation.CriterionID], observation.CriterionID), observation.Policy, observation.SubjectFingerprint))
	}
	if c.PR != "" {
		e.Evidence = append(e.Evidence, c.PR)
	}
	e.Evidence = append(e.Evidence, c.AlsoDone...)
	return e
}

func CloseoutSummary(r TaskReview) string {
	var out strings.Builder
	for _, c := range r.Checks {
		fmt.Fprintf(&out, "\n%s — %s", c.Criterion, c.Evidence)
	}
	return out.String()
}
