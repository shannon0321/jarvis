// Package membership holds the rules of several Agents working on one to-do: who is a working member, the assignment
// a member answers for and its validation, which member a message is for, what attach, detach and move may do, and
// which supervision signals are about one Agent's session rather than about the to-do. It takes plain values, keeps
// no state and imports neither the assistant root nor a sibling domain; the kind names are the wire names of the
// signals.
package membership

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// SourceLeader is the todo_agents.source of a supervisor Agent. It supervises a to-do and is never one of its members.
const SourceLeader = "leader"

// SourceSpawned is the todo_agents.source of an Agent started by another Agent of the to-do (its Via names the asker).
const SourceSpawned = "spawned"

// The states of an assignment. A row with no assignment is a member that works, as every Agent did before members.
const (
	StateWorking = "working"
	StateDone    = "done"
)

const (
	// Most is how many working members one to-do may have (and, with its pieces, one supervisor Agent supervises).
	Most = 8
	// titleMax bounds a member's title, in characters.
	titleMax = 60
	// expectMax bounds a member's estimate: a day, as a to-do's is.
	expectMax = 24 * 60
)

type Assignment = todorecord.Assignment

// Member is one Agent row of a to-do, as the rules read it.
type Member struct {
	Machine, Session, Source, Via string
	LinkedAt                      time.Time
	// Active: the row is neither released nor dismissed.
	Active     bool
	Assignment *Assignment
}

// Helper reports whether m was started by another Agent of rows whose row is still active: such a helper answers to its
// asker rather than counting as an independent worker of the to-do. Once its asker is gone, it counts as a worker.
func (m Member) Helper(rows []Member) bool {
	if m.Source != SourceSpawned || m.Via == "" {
		return false
	}
	pm, ps, ok := strings.Cut(m.Via, "/")
	if !ok || pm == "" || ps == "" {
		return false
	}
	return slices.ContainsFunc(rows, func(b Member) bool { return b.Active && b.Same(pm, ps) })
}

// Working says m is a working member: an unreleased row of an Agent that is not the to-do's supervisor Agent.
func (m Member) Working() bool { return m.Active && m.Session != "" && m.Source != SourceLeader }

// State is m's state in a list: its assignment's, else working.
func (m Member) State() string {
	if m.Assignment != nil && m.Assignment.State != "" {
		return m.Assignment.State
	}
	return StateWorking
}

// Title is m's title in a list: its assignment's, else the title of its row.
func (m Member) Title(row string) string {
	if m.Assignment != nil && m.Assignment.Title != "" {
		return m.Assignment.Title
	}
	return row
}

// Working are the working members of rows, in their order. Helpers whose asker is still assigned are excluded.
func Working(rows []Member) []Member {
	return slices.DeleteFunc(slices.Clone(rows), func(m Member) bool { return !m.Working() || m.Helper(rows) })
}

// Started is when the work began: the earliest link of any Agent of rows that is not a supervisor Agent, released ones
// included (zero: none).
func Started(rows []Member) time.Time {
	var out time.Time
	for _, m := range rows {
		if m.Source != SourceLeader && !m.LinkedAt.IsZero() && (out.IsZero() || m.LinkedAt.Before(out)) {
			out = m.LinkedAt
		}
	}
	return out
}

// Same says two rows are one Agent (machine ids compare as the caller canonicalised them).
func (m Member) Same(machine, session string) bool {
	return m.Machine == machine && m.Session == session
}

// ---- the assignment ----

// NewAssignment checks the part a new member is given and returns it. criteria name criteria of the to-do
// (todoCriteria, numbered from 1 as everywhere): each by its number ("2", "#2") or its exact text; none: the member
// shows no criterion of its own (a reader, a helper). A title is a short line; expect minutes are optional.
func NewAssignment(title string, criteria []string, expect int, todoCriteria []string) (Assignment, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Assignment{}, errors.New("a member needs a title: its part of the to-do in a short line")
	}
	if utf8.RuneCountInString(title) > titleMax {
		return Assignment{}, fmt.Errorf("the title of a member is at most %d characters", titleMax)
	}
	if expect < 0 || expect > expectMax {
		return Assignment{}, fmt.Errorf("expect_minutes is 0 (the to-do's) or at most %d", expectMax)
	}
	a := Assignment{Title: title, ExpectMinutes: expect, State: StateWorking}
	for _, c := range criteria {
		text, ok := resolve(strings.TrimSpace(c), todoCriteria)
		if !ok {
			return Assignment{}, fmt.Errorf("criterion %q is none of the to-do's (it has%s); a member's done_when names those, by number or text",
				c, Numbered(todoCriteria))
		}
		if !slices.Contains(a.Criteria, text) {
			a.Criteria = append(a.Criteria, text)
		}
	}
	return a, nil
}

func resolve(c string, todo []string) (string, bool) {
	if n, err := strconv.Atoi(strings.TrimPrefix(c, "#")); err == nil {
		if n >= 1 && n <= len(todo) {
			return todo[n-1], true
		}
		return "", false
	}
	if slices.Contains(todo, c) {
		return c, true
	}
	return "", false
}

// Numbered lists criteria as ` 1. "text" 2. "text"`, or " no criteria".
func Numbered(criteria []string) string {
	if len(criteria) == 0 {
		return " no criteria"
	}
	var b strings.Builder
	for i, c := range criteria {
		fmt.Fprintf(&b, " %d. %q", i+1, c)
	}
	return b.String()
}

// Expect is the minutes a member's clock runs: its assignment's estimate, else the to-do's.
func (m Member) Expect(todo int) int {
	if m.Assignment != nil && m.Assignment.ExpectMinutes > 0 {
		return m.Assignment.ExpectMinutes
	}
	return todo
}

// OwnClock says m has an estimate of its own: the to-do's clock is not its clock.
func (m Member) OwnClock() bool { return m.Assignment != nil && m.Assignment.ExpectMinutes > 0 }

// ClockFrom is when m's estimate clock started: its part's Since, else the moment it was linked.
func (m Member) ClockFrom() time.Time {
	if m.Assignment != nil && !m.Assignment.Since.IsZero() {
		return m.Assignment.Since
	}
	return m.LinkedAt
}

// DueAt is when m's own estimate is due, counted from ClockFrom. Zero for a member with no estimate of its own or one
// that reported its part done.
func (m Member) DueAt() time.Time {
	if !m.OwnClock() || m.State() == StateDone {
		return time.Time{}
	}
	return m.ClockFrom().Add(time.Duration(m.Assignment.ExpectMinutes) * time.Minute)
}

// Told says the supervisor was told of this estimate falling due already.
func (m Member) Told() bool { return m.Assignment != nil && !m.Assignment.DueToldAt.IsZero() }

// ---- which member a message is for ----

// Pick is the member a message about a to-do is for: the one named (by session id or a prefix of it), the only
// working one when none is named, else a refusal that lists the working members and says nothing was done. found false
// with an empty refusal: the to-do has no working member.
func Pick(rows []Member, named string, rowTitle func(Member) string) (m Member, found bool, refusal string) {
	members := Working(rows)
	if _, session, qualified := strings.Cut(strings.TrimSpace(named), "/"); qualified { // as todo_get prints it
		named = session
	}
	named = strings.TrimSpace(named)
	switch {
	case len(members) == 0:
		return Member{}, false, ""
	case named != "":
		var hit []Member
		for _, c := range members {
			if c.Session == named || len(named) >= 4 && strings.HasPrefix(c.Session, named) {
				hit = append(hit, c)
			}
		}
		if len(hit) == 1 {
			return hit[0], true, ""
		}
		return Member{}, false, fmt.Sprintf("session_id %q names %s of the to-do's members; %s", named, countWord(len(hit)), List(members, rowTitle))
	case len(members) == 1:
		return members[0], true, ""
	}
	return Member{}, false, "this to-do has several working members: name the one it is for (session_id), nothing was done; " + List(members, rowTitle)
}

func countWord(n int) string {
	if n == 0 {
		return "none"
	}
	return "more than one"
}

// List is the members as one message: "members: <session> (title, state); ...".
func List(members []Member, rowTitle func(Member) string) string {
	parts := make([]string, 0, len(members))
	for _, m := range members {
		title := m.Title("")
		if title == "" && rowTitle != nil {
			title = rowTitle(m)
		}
		parts = append(parts, fmt.Sprintf("%s (%s, %s)", m.Session, title, m.State()))
	}
	return "members: " + strings.Join(parts, "; ")
}

// Only is the one working member that match says yes to; false when none or several do (nothing is then sent to a guess).
func Only(rows []Member, match func(Member) bool) (Member, bool) {
	var hit []Member
	for _, m := range Working(rows) {
		if match(m) {
			hit = append(hit, m)
		}
	}
	if len(hit) != 1 {
		return Member{}, false
	}
	return hit[0], true
}

// Hint is what a message for one member of a to-do says when no member could be named: it was sent to none, and the
// members are listed to be named by their session.
func Hint(rows []Member, rowTitle func(Member) string) string {
	return "this to-do has several working members and none could be named for this: nothing was sent to a guess; name the member (session_id); " +
		List(Working(rows), rowTitle)
}

// Others counts the working members other than machine/session whose part is not reported done and that alive says
// are still going: the Agents a done report does not yet complete the to-do over.
func Others(rows []Member, machine, session string, alive func(Member) bool) int {
	n := 0
	for _, m := range Working(rows) {
		if !m.Same(machine, session) && m.State() != StateDone && (alive == nil || alive(m)) {
			n++
		}
	}
	return n
}

// Left says the Agent session was a row of the to-do and is no more: every row of it is released or dismissed. A session
// the to-do never had is not left (it is not the to-do's to judge).
func Left(rows []Member, session string) bool {
	seen := false
	for _, m := range rows {
		if m.Session == session {
			if m.Active {
				return false
			}
			seen = true
		}
	}
	return seen
}

// ---- a task planned for several Agents ----

// CheckTeam says whether a task may be planned for n Agents that share its one to-do: at least two (one is a task as
// any other), at most Most.
func CheckTeam(n int) error {
	if n < 2 || n > Most {
		return fmt.Errorf("workers lists 2 to %d Agents that share the to-do, not %d; one Agent needs no workers", Most, n)
	}
	return nil
}

// ---- attach ----

// View is a to-do as attach sees it.
type View struct {
	ID string
	// Open: not closed. Supervised: the caller supervises it.
	Open, Supervised bool
	Members          []Member
}

// CheckAttach says whether the Agent machine/session may join target as a member. It returns the one sentence that
// refuses it.
func CheckAttach(machine, session string, target View) error {
	if !target.Open {
		return fmt.Errorf("to-do %s is closed; nothing was changed", target.ID)
	}
	if !target.Supervised {
		return fmt.Errorf("to-do %s is not supervised from here; nothing was changed", target.ID)
	}
	for _, m := range target.Members {
		if m.Active && m.Same(machine, session) {
			return fmt.Errorf("that Agent is a member of to-do %s already; nothing was changed", target.ID)
		}
	}
	if len(Working(target.Members)) >= Most {
		return fmt.Errorf("to-do %s has %d working members already, the most; nothing was changed", target.ID, Most)
	}
	return nil
}

// Load is how many members one supervisor Agent supervises at a time (the bound is Most): each piece counts its working
// members, at least one while it is open (its Agent may not be linked yet); the request's own to-do counts only its
// members, when it is member-supervised.
func Load(pieces []int, own int) int {
	n := own
	for _, p := range pieces {
		n += max(p, 1)
	}
	return n
}
