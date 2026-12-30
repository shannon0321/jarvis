package prompts

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// RenderCompactInstructions follows the owner's configured language while preserving quoted source wording.
func RenderCompactInstructions(language string) string {
	return render("assistant/compact_instructions", struct{ Language string }{language})
}

// RecoveryEntry keeps a source reference and the text it contributes to recovery.
type RecoveryEntry struct {
	Source, Text string
	Scope        string // a standing rule's, named beside its source
	DecisionTask string // decisions share their task reference after selection
	Closed       bool   // a recent choice on a closed task only uses spare room
	todo         *recoveryTodo
	standing     bool
}

// RecoveryStandingRule carries an owner's Knowledge rule in full after context loss.
func RecoveryStandingRule(rule StandingRule) RecoveryEntry {
	return RecoveryEntry{Source: "knowledge/" + rule.Name, Scope: rule.Scope, Text: rule.Rule, standing: true}
}

// CompactRecovery are the records a conversation goes on from once its context is lost: after a compaction
// (RenderBoundedCompactRecovery) and in the next native segment of the main conversation (RenderSessionRolloverHandoff).
type CompactRecovery struct {
	PinsUnavailable               bool
	Language, ID                  string
	State, Rules, Decisions, Pins []RecoveryEntry
	Finished                      []RecoveryEntry
	// FoldedDecisions counts the owner's older decisions on closed to-dos left out of Decisions.
	FoldedDecisions int
	// Knowledge indexes knowledge pages to re-read if needed (Main's top 5 on rollover, or a worker's pages read so far).
	Knowledge []RecoveryEntry
	// Images index the pictures of recent user turns by reference only: the pictures are not carried.
	Images []RecoveryEntry
}

// RecoverySection is one group of selected records shared by the prompt and the handoff receipt.
type RecoverySection struct {
	Kind    string
	Entries []RecoveryEntry
}

// Sections groups only the choices that fit. Each task starts with its full reference even when a larger
// choice from that task had to be skipped. The individual decisions stay in recency order within each task.
func (d CompactRecovery) Sections() []RecoverySection {
	sections := []RecoverySection{{"state", d.State}, {"finished", d.Finished}, {"rules", d.Rules}}
	tasks := make(map[string]int)
	for _, e := range d.Decisions {
		i, seen := tasks[e.DecisionTask]
		if !seen {
			i = len(sections)
			tasks[e.DecisionTask] = i
			sections = append(sections, RecoverySection{Kind: "decisions"})
			e.Source = "todo/" + e.DecisionTask + "/" + e.Source
		}
		sections[i].Entries = append(sections[i].Entries, e)
	}
	if d.FoldedDecisions > 0 {
		sections = append(sections, RecoverySection{"folded", []RecoveryEntry{{Text: render("assistant/recovery_folded", d.FoldedDecisions)}}})
	}
	return append(sections, RecoverySection{"quotes", d.Pins}, RecoverySection{"knowledge", d.Knowledge}, RecoverySection{"images", d.Images})
}

func RenderCompactRecovery(d CompactRecovery) string { return render("assistant/compact_recovery", d) }

// RenderBoundedCompactRecovery budgets the recovery records other than standing Knowledge rules.
func RenderBoundedCompactRecovery(data CompactRecovery, budget int) string {
	d, ok := data.within(budget, RenderCompactRecovery)
	if !ok {
		return ""
	}
	return RenderCompactRecovery(d)
}

// Within keeps standing Knowledge rules and fits the other records into budget bytes.
func (data CompactRecovery) Within(budget int) CompactRecovery {
	d, _ := data.within(budget, func(r CompactRecovery) string { return render("assistant/recovery_records", r.Sections()) })
	return d
}

// within budgets the optional records and sanitizes text for a context block.
func (data CompactRecovery) within(budget int, render func(CompactRecovery) string) (CompactRecovery, bool) {
	d := data
	d.State, d.Finished, d.Rules, d.Decisions, d.Pins, d.Knowledge, d.Images = nil, nil, nil, nil, nil, nil, nil
	// The ordinary recovery budget still makes room for task state and references.
	// Standing Knowledge rules carry their own full text, independently of that budget.
	var standing, otherRules []RecoveryEntry
	for _, e := range data.Rules {
		if e.standing {
			e.Source, e.Text = ContextBody(e.Source), ContextBody(e.Text)
			standing = append(standing, e)
		} else {
			otherRules = append(otherRules, e)
		}
	}
	// Charge each entry its rendered frame plus its exact body. Reordering choices within a task
	// leaves one task reference and one decision ID per choice, so it cannot change the total.
	used := len(render(d))
	available := budget - used
	if available < 0 {
		d.Rules = standing
		return d, len(standing) > 0
	}
	// Each section gets a first pass. Preserve source order even if a long,
	// indivisible quote has to wait for the unused shares of other sections.
	type section struct {
		in     []RecoveryEntry
		out    *[]RecoveryEntry
		share  int
		state  bool
		clip   bool // pass 2 clips rune-safely instead of dropping overlong entries (non-negotiable Rules)
		chosen map[int]RecoveryEntry
	}
	rules := section{in: otherRules, out: &d.Rules, share: 20, clip: true}
	state := section{in: data.State, out: &d.State, share: 25, state: true}
	// Decisions arrive open first. Only the open ones compete for a share alongside live state.
	open := 0
	for open < len(data.Decisions) && !data.Decisions[open].Closed {
		open++
	}
	choices := section{in: data.Decisions[:open], out: &d.Decisions, share: 37}
	pins := section{in: data.Pins, out: &d.Pins, share: 18}
	knowledge := section{in: data.Knowledge, out: &d.Knowledge}
	if len(data.Knowledge) > 0 {
		state.share, choices.share, pins.share, knowledge.share = 22, 33, 15, 10
	}
	add := func(s *section, room int, first bool) {
		for i, e := range s.in {
			if room <= 0 {
				break
			}
			allowClip := s.clip && !first
			if _, ok := s.chosen[i]; ok || len(e.Source) > room || !s.state && !allowClip && len(e.Text) > room {
				continue
			}
			entry := e
			entry.Source, entry.DecisionTask, entry.Text = ContextBody(e.Source), ContextBody(e.DecisionTask), ""
			*s.out = append(*s.out, entry)
			overhead := len(render(d)) - used
			limit := room - overhead
			text := ContextBody(e.Text)
			if s.state {
				// Reserve a minimal actionable state before expanding any background.
				if first {
					limit = min(limit, 256)
				} else {
					limit = min(limit, 512)
				}
				if e.todo != nil {
					entry.Text = e.todo.fit(limit)
				} else {
					entry.Text = textfmt.ClipBytes(text, limit)
				}
			} else if len(text) <= limit {
				entry.Text = text
			} else if allowClip {
				entry.Text = textfmt.ClipBytes(text, limit)
			}
			if strings.TrimSpace(entry.Text) == "" || len(entry.Text) > limit {
				*s.out = (*s.out)[:len(*s.out)-1]
				continue
			}
			(*s.out)[len(*s.out)-1] = entry
			if s.chosen != nil {
				s.chosen[i] = entry
			}
			cost := overhead + len(entry.Text)
			used += cost
			room -= cost
		}
	}
	for _, s := range []*section{&rules, &state, &choices, &pins, &knowledge} {
		s.chosen = map[int]RecoveryEntry{}
		add(s, available*s.share/100, true)
	}
	for _, s := range []*section{&rules, &state, &knowledge, &pins, &choices} {
		add(s, budget-used, false)
		*s.out = (*s.out)[:0]
		for i := range s.in {
			if e, ok := s.chosen[i]; ok {
				*s.out = append(*s.out, e)
			}
		}
	}
	// Open tasks arrive in urgency and recency order. Bounded fields are
	// the only expansion candidates. Spare bytes do not invite more history.
	for i, e := range d.State {
		if e.todo == nil {
			continue
		}
		room := min(1200, len(e.Text)+budget-used)
		if room > len(e.Text) {
			d.State[i].Text = e.todo.fit(room)
			used += len(d.State[i].Text) - len(e.Text)
		}
	}
	// History and pictures use only the space left after both passes. They need no reordering.
	add(&section{in: data.Finished, out: &d.Finished}, budget-used, false)
	add(&section{in: data.Decisions[open:], out: &d.Decisions}, budget-used, false)
	add(&section{in: data.Images, out: &d.Images}, budget-used, false)
	d.Rules = append(standing, d.Rules...)
	return d, true
}

// RecoveryTodo supplies references for an open task. Notes and DoneWhen add previews, for a reader without todo_get: to
// the others a criterion cut short says nothing they could act on, and takes the room of the tasks after it.
type RecoveryTodo struct {
	ID, Title, Stage, State, Notes string
	DoneWhen, Agents               []string
	// The live supervision state a conversation acts on: each criterion's state in the to-do's order (pending, met,
	// not_met), whether the task waits for the owner or an escalation, and when its check is due with
	// the note left for it.
	CriterionStates      []string
	OwnerWait, Escalated bool
	NextCheck            *time.Time
	CheckNote            string
	// For the main conversation: the workers' open questions, oldest first, and the latest done report.
	Questions []string
	Report    string
}

// The limits of one recovery state entry.
const (
	recoveryTitleRunes      = 120
	recoveryBackgroundRunes = 160
	recoveryCriterionRunes  = 80
	recoveryCriteria        = 4
	recoveryAgents          = 4
	recoveryReportRunes     = 600
)

type recoveryTodo struct {
	ID, Stage, State, Title, Background string
	Agents, DoneWhen                    []string
	MoreAgents, MoreCriteria, Criteria  int
	Met, NotMet                         int
	OwnerWait, Escalated                bool
	Check, CheckNote                    string
	Questions                           []string
	Report                              string
}

// RecoveryTodoEntry retains only bounded previews in the prepared recovery cache.
func RecoveryTodoEntry(t RecoveryTodo) RecoveryEntry {
	line := func(s string, runes int) string { return clipRunes(ContextBody(oneLine(s)), runes) }
	d := &recoveryTodo{ID: t.ID, Stage: t.Stage, State: t.State, Title: line(t.Title, recoveryTitleRunes),
		Background: line(firstMeaningfulLine(t.Notes), recoveryBackgroundRunes), Criteria: max(len(t.DoneWhen), len(t.CriterionStates)), MoreAgents: len(t.Agents),
		OwnerWait: t.OwnerWait, Escalated: t.Escalated,
		CheckNote: line(t.CheckNote, recoveryBackgroundRunes)}
	for _, q := range t.Questions {
		d.Questions = append(d.Questions, line(q, recoveryReportRunes))
	}
	d.Report = line(t.Report, recoveryReportRunes)
	if t.NextCheck != nil {
		d.Check = t.NextCheck.UTC().Format(time.RFC3339)
	}
	for _, state := range t.CriterionStates {
		switch state {
		case "met":
			d.Met++
		case "not_met":
			d.NotMet++
		}
	}
	for _, a := range t.Agents[:min(len(t.Agents), recoveryAgents)] {
		d.Agents = append(d.Agents, ContextBody(a))
	}
	for _, c := range t.DoneWhen[:min(len(t.DoneWhen), recoveryCriteria)] {
		d.DoneWhen = append(d.DoneWhen, line(firstMeaningfulLine(c), recoveryCriterionRunes))
	}
	return RecoveryEntry{Source: "todo/" + t.ID, todo: d}
}

// fit is the entry within room bytes: the action and references stay whole, the rest is cut.
func (t recoveryTodo) fit(room int) string {
	d := recoveryTodo{ID: t.ID, Stage: t.Stage, State: t.State, MoreAgents: t.MoreAgents, Criteria: t.Criteria, MoreCriteria: t.Criteria,
		Met: t.Met, NotMet: t.NotMet, OwnerWait: t.OwnerWait, Escalated: t.Escalated, Check: t.Check}
	renderEntry := func() string { return render("assistant/compact_recovery_todo", d) }
	if len(renderEntry()) > room {
		return ""
	}
	// What a worker asked or finished is said nowhere else: it takes the room first.
	addText := func(field *string, text string) {
		if text == "" {
			return
		}
		*field = text
		if excess := len(renderEntry()) - room; excess > 0 {
			*field = textfmt.ClipBytes(text, len(text)-excess)
		}
	}
	for _, q := range t.Questions {
		d.Questions = append(d.Questions, "")
		addText(&d.Questions[len(d.Questions)-1], q)
		if d.Questions[len(d.Questions)-1] == "" {
			d.Questions = d.Questions[:len(d.Questions)-1]
			break
		}
	}
	addText(&d.Report, t.Report)
	for _, a := range t.Agents {
		// An opaque reference is useful only whole. Reclaimed room belongs to
		// the task details when an identifier alone exceeds the initial share.
		if len(a) > 256 {
			break
		}
		d.Agents = append(d.Agents, a)
		d.MoreAgents--
		if len(renderEntry()) > room {
			d.Agents = d.Agents[:len(d.Agents)-1]
			d.MoreAgents++
			break
		}
	}
	addText(&d.Title, t.Title)
	addText(&d.CheckNote, t.CheckNote)
	for _, c := range t.DoneWhen {
		if c == "" {
			break
		}
		d.DoneWhen = append(d.DoneWhen, c)
		d.MoreCriteria--
		if len(renderEntry()) > room {
			d.DoneWhen = d.DoneWhen[:len(d.DoneWhen)-1]
			d.MoreCriteria++
			break
		}
	}
	addText(&d.Background, t.Background)
	return renderEntry()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// firstMeaningfulLine is the first line of s that says something: not blank, not a heading, markup or structured data.
func firstMeaningfulLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimLeft(oneLine(line), ">*- ")
		if line != "" && !strings.ContainsRune("#{[<`|", rune(line[0])) {
			return line
		}
	}
	return ""
}
