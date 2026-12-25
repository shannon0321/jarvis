// Package related validates explicit to-do links and traverses their undirected graph.
package related

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	MaxTargets       = 32
	DefaultReadLimit = 8
)

// Decode preserves the distinction between an omitted list and an empty replacement.
func Decode(raw json.RawMessage) (*[]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil || ids == nil {
		return nil, fmt.Errorf("related_to must be an array of to-do IDs")
	}
	return &ids, nil
}

// Resolve normalizes one list. resolveSlot is present only for links within a plan.
func Resolve(self string, ids []string, exists func(string) bool, resolveSlot func(string) (string, error)) ([]string, error) {
	var problems []error
	if len(ids) > MaxTargets {
		problems = append(problems, fmt.Errorf("related_to accepts at most %d entries", MaxTargets))
	}
	out := make([]string, 0, len(ids))
	for _, ref := range ids {
		ref = strings.TrimSpace(ref)
		id := ref
		if strings.HasPrefix(ref, "#") && resolveSlot != nil {
			resolved, err := resolveSlot(ref)
			if err != nil {
				problems = append(problems, fmt.Errorf("related_to: %w", err))
				continue
			}
			id = resolved
		} else if !strings.HasPrefix(id, "todo_") || !exists(id) {
			problems = append(problems, fmt.Errorf("related_to: no to-do %q", ref))
			continue
		}
		if id == self {
			problems = append(problems, fmt.Errorf("related_to cannot refer to the to-do itself (%q)", ref))
			continue
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Compact(out), errors.Join(problems...)
}

// Reachable returns the other vertices in the same component, ordered by ID.
func Reachable(self string, neighbors func(string) []string) []string {
	seen := map[string]bool{self: true}
	queue := []string{self}
	for i := 0; i < len(queue); i++ {
		for _, id := range neighbors(queue[i]) {
			if !seen[id] {
				seen[id] = true
				queue = append(queue, id)
			}
		}
	}
	out := queue[1:]
	slices.Sort(out)
	return out
}

// Compact retains only direct links up to DefaultReadLimit, ordering active links first.
func Compact(direct, _ []string, active func(string) bool) []string {
	ids := make([]string, 0, min(len(direct), DefaultReadLimit))
	for _, id := range direct {
		if len(ids) >= DefaultReadLimit {
			return ids
		}
		if active == nil || active(id) {
			ids = append(ids, id)
		}
	}
	if active != nil {
		for _, id := range direct {
			if len(ids) >= DefaultReadLimit {
				break
			}
			if !active(id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

type Session struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
}

type Summary struct {
	TodoID     string    `json:"todo_id"`
	Title      string    `json:"title"`
	Status     string    `json:"status"`
	Stage      string    `json:"stage,omitempty"`
	Workers    []Session `json:"execution_sessions,omitempty"`
	Supervisor *Session  `json:"supervisor_session,omitempty"`
}

// Cursor identifies the exact caller-visible read view, including its history mode.
type Cursor struct {
	Brief           bool   `json:"brief"`
	Criterion       *int   `json:"criterion"`
	ReportCursor    string `json:"report_cursor"`
	Version         string `json:"state_version"`
	History         bool   `json:"include_related_history"`
	IncludeNotes    bool   `json:"include_notes"`
	IncludeEvidence bool   `json:"include_evidence"`
	IncludeReports  bool   `json:"include_reports"`
}

// criterion is the one criterion this cursor reads, 0 for all of them.
func (c Cursor) criterion() int {
	if c.Criterion == nil {
		return 0
	}
	return *c.Criterion
}

// ResultOptions carries optional rendering context for compact text output.
type ResultOptions struct {
	Scope          readview.Scope
	ReportHead     string
	NextReport     string
	Force          bool
	TotalReachable int
	CriterionIDs   []string          // In the order of the rendered done_when list.
	InlineProofs   map[string]string // each criterion's evidence in done_when, which the read shows
	FullEvidence   bool              // the evidence records as JSON (include_evidence=true), not one line each
}

// EvidenceProofRunes is how much of a proof a compact evidence line shows, as one line, when done_when shows no
// evidence of its criterion (as much as todoread.EvidenceRunes).
const EvidenceProofRunes = 240

type textCriterionEvidence struct {
	Criterion          int       `json:"criterion,omitempty"`
	CriterionID        string    `json:"criterion_id,omitempty"`
	SubjectFingerprint string    `json:"subject_fingerprint"`
	VerifierID         string    `json:"verifier_id"`
	Policy             string    `json:"policy"`
	Result             string    `json:"result"`
	VerifiedAt         time.Time `json:"verified_at"`
	TTL                int64     `json:"ttl"`
	Proof              string    `json:"proof,omitempty"`
	Expired            bool      `json:"expired"`
	Reusable           bool      `json:"reusable"`
}

// compactEvidenceText is the evidence by criterion number. Its proofs are left out where done_when shows them
// (whole: the same text; in a summary: any evidence, so that a criterion has one conclusion).
func compactEvidenceText(evidence []assistantwire.CriterionEvidenceView, opts ResultOptions) []textCriterionEvidence {
	out := make([]textCriterionEvidence, 0, len(evidence))
	for _, ev := range evidence {
		proof, inline := ev.Proof, opts.InlineProofs[ev.CriterionID]
		if trimmed := strings.TrimSpace(proof); trimmed != "" && inline == trimmed || !opts.FullEvidence && inline != "" {
			proof = ""
		}
		number, id := slices.Index(opts.CriterionIDs, ev.CriterionID)+1, ev.CriterionID
		if number != 0 {
			id = ""
		}
		out = append(out, textCriterionEvidence{
			Criterion:          number,
			CriterionID:        id,
			SubjectFingerprint: ev.SubjectFingerprint,
			VerifierID:         ev.VerifierID,
			Policy:             ev.Policy,
			Result:             ev.Result,
			VerifiedAt:         ev.VerifiedAt,
			TTL:                ev.TTL,
			Proof:              proof,
			Expired:            ev.Expired,
			Reusable:           ev.Reusable,
		})
	}
	return out
}

// evidenceLines is the evidence one line each: what a reuse in task_review verification needs, and the conclusion of a
// proof only when done_when shows none.
func evidenceLines(list []textCriterionEvidence) string {
	var b strings.Builder
	b.WriteString("criterion_evidence (include_evidence=true for the records):\n")
	for _, ev := range list {
		which := fmt.Sprintf("#%d", ev.Criterion)
		if ev.Criterion == 0 {
			which = fmt.Sprintf("%q", ev.CriterionID)
		}
		fmt.Fprintf(&b, "- %s %s %s subject_fingerprint=%q verifier=%s", which, ev.Result, ev.Policy, ev.SubjectFingerprint, ev.VerifierID)
		if ev.Expired {
			b.WriteString(" expired")
		} else if ev.Reusable {
			b.WriteString(" reusable")
		}
		if proof := textfmt.ClipMiddle(ev.Proof, EvidenceProofRunes); proof != "" {
			fmt.Fprintf(&b, " proof: %s", proof)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func formatCompactPeers(peers []Summary, totalReachable int) string {
	var b strings.Builder
	if totalReachable > len(peers) {
		fmt.Fprintf(&b, "related_todos: (showing %d direct of %d reachable; pass include_related_history=true for all)\n", len(peers), totalReachable)
	} else {
		b.WriteString("related_todos:\n")
	}
	for _, p := range peers {
		fmt.Fprintf(&b, "- %s [%s] %q", p.TodoID, p.Status, p.Title)
		var refs []string
		if p.Supervisor != nil {
			refs = append(refs, "supervisor="+p.Supervisor.MachineID+"/"+p.Supervisor.SessionID)
		}
		if len(p.Workers) > 0 {
			workers := make([]string, 0, len(p.Workers))
			for _, w := range p.Workers {
				workers = append(workers, w.MachineID+"/"+w.SessionID)
			}
			refs = append(refs, "workers="+strings.Join(workers, ","))
		}
		if len(refs) > 0 {
			fmt.Fprintf(&b, " (%s)", strings.Join(refs, "; "))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (c Cursor) Result(view any, peers []Summary, evidence []assistantwire.CriterionEvidenceView, render func() string) proto.ToolResult {
	res, _ := c.ResultWithOptions(view, peers, evidence, ResultOptions{}, render)
	return res
}

func (c Cursor) ResultWithOptions(view any, peers []Summary, evidence []assistantwire.CriterionEvidenceView, opts ResultOptions, render func() string) (proto.ToolResult, bool) {
	version := opts.Scope.Sign("todo", c.History, c.Brief, c.Criterion, c.ReportCursor, view, peers, opts.TotalReachable, evidence, opts.ReportHead)
	// A plain read asks for nothing beyond the view itself, so a repeat of it may answer with what changed alone.
	plain := !c.IncludeNotes && !c.IncludeEvidence && !c.IncludeReports && c.ReportCursor == ""
	unchanged := version != "" && c.Version == version && !opts.Force && plain
	text := fmt.Sprintf("state_version: %s\n", version)
	if opts.NextReport != "" {
		text += "report_cursor: " + opts.NextReport + "\n"
	}
	var overview string
	delta := false
	if unchanged {
		text += "unchanged: true\n"
		peers, evidence = nil, nil
	} else {
		overview = render()
		if len(evidence) > 0 && opts.FullEvidence {
			data, _ := json.Marshal(compactEvidenceText(evidence, opts))
			overview += "criterion_evidence: " + string(data) + "\n"
		} else if len(evidence) > 0 {
			overview += evidenceLines(compactEvidenceText(evidence, opts))
		}
		related := ""
		if len(peers) > 0 && c.History {
			data, _ := json.Marshal(peers)
			related = "related_todos: " + string(data) + "\n"
		} else if len(peers) > 0 {
			related = formatCompactPeers(peers, opts.TotalReachable)
		}
		body, viewName := overview+related, fmt.Sprint(c.History, c.Brief, c.criterion())
		var changes string
		if plain && !opts.Force && c.Version != "" {
			if prev, ok := opts.Scope.Kept(c.Version, viewName); ok {
				changes, delta = readview.Delta(prev, body)
			}
		}
		if plain {
			opts.Scope.Keep(version, viewName, body)
		}
		switch {
		case delta:
			// The text changes alone. Structured readers still get the related records for the new version.
			overview, related = "delta since your state_version (omit it to read the whole view):\n"+changes, ""
		case opts.Force:
			overview = "refresh: new specification\n" + overview
		case c.Version != "":
			overview = "refresh: view changed or explicit detail requested\n" + overview
		}
		text = overview + text + related
	}
	if !opts.FullEvidence {
		evidence = nil // the text has a line of each; the records whole only when asked (some runtimes show a model this)
	}
	result := proto.TextResult(text, false)
	result.StructuredContent, _ = json.Marshal(struct {
		ReportCursor      string                                `json:"report_cursor,omitempty"`
		Text              string                                `json:"text,omitempty"`
		StateVersion      string                                `json:"state_version"`
		Unchanged         bool                                  `json:"unchanged,omitempty"`
		Delta             bool                                  `json:"delta,omitempty"`
		RelatedTodos      []Summary                             `json:"related_todos,omitempty"`
		CriterionEvidence []assistantwire.CriterionEvidenceView `json:"criterion_evidence,omitempty"`
	}{opts.NextReport, overview, version, unchanged, delta, peers, evidence})
	return result, unchanged
}
