// Package todoread formats a to-do snapshot that a caller is authorized to read.
package todoread

import (
	"cmp"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/repositorywire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type Overview struct {
	Brief                                            bool
	Criterion                                        *int
	Line, Title, DoneBy, DoneReason, StartError      string
	Origin, PlanID, Stage, PRURL, Notes, Responsible string
	CreatedAt, UpdatedAt                             time.Time
	DoneAt, RemindAt, RemindedAt, StartFailedAt      *time.Time
	Concern, Managed, CanonicalRepository            bool
	SpecRevision                                     int
	NotesMode                                        NotesMode `json:"-"`
	FullEvidence                                     bool      `json:"-"` // done_when evidence whole, not one line of EvidenceRunes
	Criteria                                         []managerstore.TodoCriterion
}

// EvidenceRunes is how much of one done_when entry's evidence a read shows, as one line, unless it asks for evidence
// whole: the conclusion of its proof.
const EvidenceRunes = 240

func WriteOverview(b *strings.Builder, t Overview, loc *time.Location, layout string) {
	b.WriteString(t.Line + "\n")
	if t.Managed && t.Title != textfmt.Clip(textfmt.OneLine(t.Title), 120) {
		fmt.Fprintf(b, "full title: %q\n", t.Title)
	}
	if !t.Brief {
		fmt.Fprintf(b, "created %s, updated %s\n", t.CreatedAt.In(loc).Format(layout), t.UpdatedAt.In(loc).Format(layout))
	}
	if t.StartFailedAt != nil {
		fmt.Fprintf(b, "did not start %s: not done, it still waits on the owner. The owner can retry from the task card, or task_plan with this todo_id takes it up\n",
			t.StartFailedAt.In(loc).Format(layout))
	} else if t.DoneAt != nil {
		fmt.Fprintf(b, "done %s", t.DoneAt.In(loc).Format(layout))
		if t.DoneBy != "" {
			fmt.Fprintf(b, " (by %s: %s)", t.DoneBy, textfmt.Clip(textfmt.OneLine(t.DoneReason), 600))
		}
		b.WriteString("\n")
	}
	if t.StartError != "" {
		fmt.Fprintf(b, "failed to start: %s\n", textfmt.Clip(textfmt.OneLine(t.StartError), 200))
	}
	if t.RemindAt != nil && t.RemindedAt != nil {
		fmt.Fprintf(b, "reminder pushed %s\n", t.RemindedAt.In(loc).Format(layout))
	}
	if t.Concern {
		fmt.Fprintf(b, "a concern the user raised in conversation %s: it closes only with todo_update state done and a report\n", t.Origin)
	} else if t.Origin != "" {
		fmt.Fprintf(b, "a task from conversation %s", t.Origin)
		if t.PlanID != "" {
			fmt.Fprintf(b, " (plan %s)", t.PlanID)
		}
		b.WriteString("\n")
	}
	if t.Stage != "" || t.PRURL != "" {
		if t.CanonicalRepository {
			fmt.Fprintf(b, "stage %s\n", cmp.Or(t.Stage, "-"))
		} else {
			fmt.Fprintf(b, "stage %s %s\n", cmp.Or(t.Stage, "-"), t.PRURL)
		}
	}
	if notes := strings.TrimSpace(t.Notes); notes != "" {
		writeNotes(b, t, notes)
	}
	if t.Managed {
		b.WriteString("done_when (current reports, not a task acceptance):\n")
		if t.Brief || t.Criterion != nil {
			fmt.Fprintf(b, "spec_rev=%d criteria=%d\n", t.SpecRevision, len(t.Criteria))
		}
		for i, c := range t.Criteria {
			if t.Criterion != nil && i+1 != *t.Criterion {
				continue
			}
			if t.Brief && !t.FullEvidence {
				fmt.Fprintf(b, "%d. [%s] %s\n", i+1, c.State, c.By)
				continue
			}
			fmt.Fprintf(b, "%d. [%s] %s", i+1, c.State, c.Criterion)
			if c.By != "" {
				fmt.Fprintf(b, " — %s", c.By)
			}
			if c.At != nil {
				fmt.Fprintf(b, " at %s", c.At.In(loc).Format(layout))
			}
			if c.Evidence != "" && t.FullEvidence {
				fmt.Fprintf(b, "\n   %s", c.Evidence)
			} else if c.Evidence != "" {
				fmt.Fprintf(b, "\n   %s", textfmt.ClipMiddle(c.Evidence, EvidenceRunes))
			}
			b.WriteString("\n")
		}
	}
	if t.Responsible != "" {
		b.WriteString(t.Responsible + "\n")
	}
}

func writeNotes(b *strings.Builder, t Overview, notes string) {
	rev := ""
	if t.Managed {
		rev = fmt.Sprintf(", spec_rev=%d", t.SpecRevision)
	}
	switch n := utf8.RuneCountInString(notes); {
	case t.NotesMode == NotesFolded:
		fmt.Fprintf(b, "notes: (unchanged since you read them, %d characters%s; include_notes=true to re-read)\n", n, rev)
	case t.NotesMode == NotesOmitted:
		fmt.Fprintf(b, "notes: (omitted, %d characters%s; include_notes=true for full notes)\n", n, rev)
	case !t.Managed:
		b.WriteString("notes:\n" + textfmt.Clip(notes, 4000) + "\n")
	default:
		b.WriteString("notes:\n" + notes + "\n")
	}
}

// LineData contains the fields shared by the list and detail tool views.
type LineData struct {
	ID, Title, Project, Piece, ResponsibleKind, ResponsibleName string
	Failed, Done, Concern, Task, Reminded, Pinned               bool
	RemindAt                                                    *time.Time
	// Live is how many of its bound worker Agents run now as their computers list them (not the bindings), when
	// LiveKnown (the supervision watch looked at it); Stalled is why nothing moves it ("" when something does).
	Live      int
	LiveKnown bool
	Starting  bool
	Stalled   string
}

func Line(d LineData, loc *time.Location, layout string) string {
	var b strings.Builder
	state := "open"
	if d.Done {
		state = "done"
	}
	if d.Failed {
		state = "failed to start"
	}
	if d.Concern {
		state += ", concern"
	} else if d.Task {
		state += ", task"
	}
	if d.Pinned {
		state += ", pinned"
	}
	fmt.Fprintf(&b, "%s %q [%s]", d.ID, textfmt.Clip(textfmt.OneLine(d.Title), 120), state)
	if d.Project != "" {
		fmt.Fprintf(&b, " · project %s", d.Project)
	}
	b.WriteString(d.Piece)
	if d.RemindAt != nil {
		fmt.Fprintf(&b, " · remind %s", d.RemindAt.In(loc).Format(layout))
		if d.Reminded {
			b.WriteString(" (pushed)")
		}
	}
	if d.LiveKnown && !d.Done {
		fmt.Fprintf(&b, " · worker_live=%d", d.Live)
	}
	if d.Starting {
		b.WriteString(" · worker_starting=true")
	}
	if d.Stalled != "" && !d.Done {
		fmt.Fprintf(&b, " · stalled: %s", d.Stalled)
	}
	if d.ResponsibleKind != "" {
		fmt.Fprintf(&b, " · responsible %s: %s", d.ResponsibleKind, textfmt.Clip(textfmt.OneLine(d.ResponsibleName), 80))
	}
	return b.String()
}

// Compare orders open tasks before completed ones, with the latest pins first.
func Compare(aDone, aPin *time.Time, aCreated time.Time, bDone, bPin *time.Time, bCreated time.Time) int {
	if aDone == nil && bDone != nil {
		return -1
	}
	if bDone == nil && aDone != nil {
		return 1
	}
	if aPin != nil && bPin == nil {
		return -1
	}
	if aPin == nil && bPin != nil {
		return 1
	}
	if aPin != nil && !aPin.Equal(*bPin) {
		return bPin.Compare(*aPin)
	}
	return bCreated.Compare(aCreated)
}

// FormatRepositories writes the canonical associations in the to-do's context.
func FormatRepositories(set repositorywire.TaskSet) string {
	var b strings.Builder
	fmt.Fprintf(&b, "repositories (revision %d):\n", set.Revision)
	for _, row := range set.Repositories {
		fmt.Fprintf(&b, "- %s %s\n", row.RepoID, row.SourceSnapshot.Identity.CanonicalURL)
		for _, link := range row.Links {
			fmt.Fprintf(&b, "  %s %s\n", link.Kind, link.CanonicalURL)
			if link.Title != "" {
				fmt.Fprintf(&b, "    title: %s\n", link.Title)
			}
		}
	}
	return b.String()
}

func WriteDecision(b *strings.Builder, d managerstore.TodoDecisionRow, earlierOutcome, prior bool, at time.Time, loc *time.Location, layout string) {
	question := d.Question
	if earlierOutcome {
		question = "Earlier phase outcome"
	}
	b.WriteString("- ")
	if q := textfmt.OneLine(question); q != "" {
		b.WriteString(textfmt.Clip(q, 160) + " → ")
	}
	b.WriteString(textfmt.Clip(textfmt.OneLine(d.Choice), 160))
	if !at.IsZero() {
		phase := "current completion"
		if prior {
			phase = "earlier phase"
		}
		fmt.Fprintf(b, " [%s: %s; %s/%s]", phase, at.In(loc).Format(layout), d.SourceMachine, d.SourceSession)
	}
	if r := textfmt.OneLine(d.Reason); r != "" {
		fmt.Fprintf(b, " (%s)", textfmt.Clip(r, 160))
	}
	b.WriteString("\n")
}
