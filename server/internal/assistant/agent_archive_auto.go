package assistant

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Archiving closed sessions by themselves (#3618). A
// finished task's agent is closed a few minutes after the task (tasks_close.go) and an idle one after half a day
// (tasks_idle.go), but the closed session stays in the lists as stopped, and the few agents that matter get lost among
// them. A closed session that has been idle for archive_closed_days, and is on no to-do or only on done ones, is
// archived with the archive the apps use (agent_archives.go): reversible, nothing is deleted, it is listed under
// Archived, and a message to it restores and resumes it as ever.
//
// Never archived (autoArchivable): a session still in a host (a pane or an engine host, whatever state the host
// reads), or working, starting or with background work; one
// with a card waiting or queued input; one the manager is to wake or continue (session_work); one linked to an open
// to-do; one the owner filed under a current direction (direction_sessions_keep.go, #11515); an assistant
// conversation; a review's reviewer; a subagent's row; a session another tool owns (its archive would also move it in
// that tool); a desktop app's session, which that app's sidebar keeps whatever its age (only an archive there or the
// user's here takes it off, #3304); with no to-do, one whose last words ask the user something.

const (
	// defaultArchiveClosedDays is archive_closed_days when unset; 0 turns the pass off.
	defaultArchiveClosedDays = 3
	maxArchiveClosedDays     = 3650
)

var (
	// autoArchiveEvery is how often closed sessions are looked at (the loop's own tick is taskCloseEvery).
	autoArchiveEvery = 5 * time.Minute
	// autoArchiveBatch bounds one pass: each archive is a write of the archive records and a list refresh.
	autoArchiveBatch = 20
)

// archiveClosedAfter is how long a closed session must be idle before it is archived; 0 when the pass is off.
func (cfg Settings) archiveClosedAfter() time.Duration {
	return time.Duration(boundedIntOr(cfg.ArchiveClosedDays, 0, maxArchiveClosedDays, defaultArchiveClosedDays)) * 24 * time.Hour
}

// sessionLinks is what the to-dos say of the sessions: the ones an open to-do counts on, when the latest to-do of each
// was done, and the reviews' reviewers.
type sessionLinks struct {
	open      map[[2]string]bool
	done      map[[2]string]time.Time
	reviewers map[[2]string]bool
}

// link is what the to-dos say of machine's session.
func (l sessionLinks) link(machine, session string) (open, onTodo, reviewer bool, lastDone time.Time) {
	key := [2]string{machine, session}
	lastDone, onTodo = l.done[key]
	return l.open[key], onTodo || l.open[key], l.reviewers[key], lastDone
}

// sessionLinks reads the to-dos' links. A link that was released or dismissed no longer holds its session for an open
// to-do; for a done one it still dates the session's last use.
func (s *Service) sessionLinks() sessionLinks {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	l := sessionLinks{open: map[[2]string]bool{}, done: map[[2]string]time.Time{}, reviewers: map[[2]string]bool{}}
	for _, t := range todoRead.Entries() {
		for _, a := range t.Agents {
			key := [2]string{a.MachineID, a.SessionID}
			if a.Source == sourceReview {
				l.reviewers[key] = true
			}
			switch {
			case t.DoneAt == nil:
				if a.ReleasedAt == nil && a.DismissedAt == nil {
					l.open[key] = true
				}
			case t.DoneAt.After(l.done[key]):
				l.done[key] = *t.DoneAt
			}
		}
	}
	for key := range todoRead.ActiveOwners() { // the open to-do each agent works for, as the rest of the manager reads it
		l.open[key] = true
	}
	return l
}

// autoArchivable says whether c may be archived by itself now: closed, idle for `idle` since its last step, since its
// latest to-do was done (lastDone) and since its archive state last changed (a session the user restored is not taken
// straight back), and none of the cases above (filed: the owner filed it under a current direction).
func autoArchivable(c proto.Session, now time.Time, idle time.Duration, onOpenTodo, onTodo, reviewer bool, lastDone time.Time) bool {
	switch {
	case idle <= 0 || c.Archived || onOpenTodo || reviewer:
		return false
	case c.Assistant || c.IsSubagent || c.SourceKind != "":
		return false
	case c.AgentSurface == transcript.SurfaceDesktop:
		// The node sets source_kind only while the app has the session open; the rows it lists offline as the app's
		// sidebar does (node/sessions_offline.go) say just the surface.
		return false
	case !sessionClosed(c) || c.UpdatedAt.IsZero():
		return false
	case agentCloseBusy(c):
		return false // working, starting, a card waiting, queued input, background work
	case wakePending(c):
		return false
	case !onTodo && c.AwaitsReply:
		return false // nobody answered what it asked, and no to-do says the matter is over
	}
	last := c.UpdatedAt
	if lastDone.After(last) {
		last = lastDone
	}
	if at := c.ArchiveChangedAt; at != nil && at.After(last) {
		last = *at
	}
	return now.Sub(last) >= idle
}

// autoArchiveCandidates are the sessions on reachable machines that may be archived now (autoArchivable), by machine
// and session id.
func (s *Service) autoArchiveCandidates(ctx context.Context, now time.Time) [][2]string {
	idle := s.settings(ctx).archiveClosedAfter()
	if idle <= 0 || !s.todosLoaded() { // without the to-dos nothing says which sessions open ones count on
		return nil
	}
	links := s.sessionLinks()
	var out [][2]string
	for _, d := range s.devices(ctx) {
		if !d.Reachable {
			continue
		}
		list, err := s.sessions(ctx, d.ID)
		if err != nil {
			continue
		}
		for _, c := range list {
			open, onTodo, reviewer, lastDone := links.link(d.ID, c.SessionID)
			if autoArchivable(c, now, idle, open, onTodo, reviewer, lastDone) {
				out = append(out, [2]string{d.ID, c.SessionID})
			}
		}
	}
	return out
}

// archiveClosedSessions archives the closed sessions that are due, at most autoArchiveBatch of them, and answers how
// many it took. Each is looked at again as the archive sees it just before, with the to-dos and the filing book read
// anew: a message, a card, a to-do or a filing that came meanwhile keeps it.
func (s *Service) archiveClosedSessions(ctx context.Context, now time.Time) int {
	idle := s.settings(ctx).archiveClosedAfter()
	took := 0
	changed := map[string]bool{}
	for _, key := range s.autoArchiveCandidates(ctx, now) {
		if took >= autoArchiveBatch || ctx.Err() != nil {
			break
		}
		row, err := s.agentArchiveTarget(ctx, key[0], key[1])
		if err != nil {
			continue // gone, or an assistant conversation after all
		}
		open, onTodo, reviewer, lastDone := s.sessionLinks().link(key[0], key[1])
		if !autoArchivable(row, now, idle, open, onTodo, reviewer, lastDone) {
			continue
		}
		if err := s.noteAgentArchive(ctx, row, true); err != nil {
			s.logf("auto archive %s/%s: %v", row.MachineID, short(row.SessionID), err)
			break // the records could not be written: the next pass tries again
		}
		took++
		changed[row.MachineID] = true
		s.logf("auto archive: archived closed session %s/%s, idle since %s (restores on the next message)",
			row.MachineID, short(row.SessionID), row.UpdatedAt.UTC().Format(time.RFC3339))
	}
	for machine := range changed {
		s.publishList(machine)
	}
	return took
}

// closedSupervisorLinks returns supervisor Agent sessions (source "leader") whose to-dos have all reached a terminal
// state (accepted/done or cancelled), mapped to the latest terminal DoneAt. Any session still linked to an open to-do,
// named as Supervision.Supervisor of an open to-do (to prevent RA-5 supervisorGone), or ever linked as a non-leader
// worker on any to-do is strictly excluded.
func (s *Service) closedSupervisorLinks(now time.Time, idle time.Duration) map[[2]string]time.Time {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	open := map[[2]string]bool{}
	openSupervisors := map[string]bool{}
	workers := map[[2]string]bool{}
	closed := map[[2]string]time.Time{}
	interrupted := map[[2]string]bool{}
	for _, t := range todoRead.Entries() {
		isOpen := t.DoneAt == nil && !t.Cancelled()
		if isOpen && t.Supervision != nil && t.Supervision.Supervisor != "" {
			if m, sid, ok := parseLeaderRef(t.Supervision.Supervisor); ok {
				openSupervisors[leaderRef(s.canonical(m), sid)] = true
			}
		}
		for _, a := range t.Agents {
			if a.MachineID == "" || a.SessionID == "" {
				continue
			}
			key := [2]string{s.canonical(a.MachineID), a.SessionID}
			if a.Source != sourceLeader {
				workers[key] = true
			}
			if isOpen {
				if a.Active() {
					open[key] = true
				}
				continue
			}
			if a.Source == sourceLeader && t.DoneAt != nil && t.DoneAt.After(closed[key]) {
				closed[key] = *t.DoneAt
				interrupted[key] = t.DoneBy == db.DoneByCancelled || t.DoneBy == db.DoneBySuperseded
			}
		}
	}
	for key := range todoRead.ActiveOwners() {
		open[[2]string{s.canonical(key[0]), key[1]}] = true
	}
	for key := range closed {
		if open[key] || workers[key] || openSupervisors[leaderRef(key[0], key[1])] ||
			interrupted[key] && (idle <= 0 || now.Sub(closed[key]) < idle) {
			delete(closed, key)
		}
	}
	return closed
}

// canRetireSupervisor checks whether a closed to-do's supervisor is still managed by the archive pass.
func canRetireSupervisor(c proto.Session, lastDone time.Time) bool {
	switch {
	case c.Archived || c.Assistant || c.IsSubagent:
		return false
	case c.SourceKind != "" && c.SourceKind != proto.SourceRuntime:
		return false
	case c.AgentSurface == transcript.SurfaceDesktop:
		return false
	case wakePending(c):
		return false
	}
	if at := c.ArchiveChangedAt; at != nil && !at.Before(lastDone) {
		return false // owner restored it after the to-do closed
	}
	return true
}

// retirableSupervisors are the sessions of closed (closedSupervisorLinks) that the archive pass still has to take, in a
// stable order. Each reachable machine's list is built once, however many supervisors its closed to-dos had: those
// already archived stay in closed for good, and building the list for each of them kept a core busy.
func (s *Service) retirableSupervisors(ctx context.Context, closed map[[2]string]time.Time) [][2]string {
	machines := map[string]bool{}
	for key := range closed {
		machines[key[0]] = true
	}
	var out [][2]string
	for machine := range machines {
		d, ok := s.device(ctx, machine)
		if !ok || !d.Reachable || ctx.Err() != nil {
			continue
		}
		list, _, err := s.archivedInventory(ctx, d.ID)
		if err != nil {
			continue
		}
		for _, row := range list {
			key := [2]string{machine, row.SessionID}
			if lastDone, ok := closed[key]; ok && canRetireSupervisor(row, lastDone) {
				out = append(out, key)
			}
		}
	}
	slices.SortFunc(out, func(a, b [2]string) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) })
	return out
}

// archiveClosedSupervisors archives idle supervisor Agent sessions whose to-dos are all closed (accepted/done or
// cancelled). Regular working Agents are never touched here; they follow archiveClosedSessions. Each is looked at again
// just before its archive, as archiveClosedSessions does.
func (s *Service) archiveClosedSupervisors(ctx context.Context) int {
	if !s.todosLoaded() {
		return 0
	}
	took := 0
	changed := map[string]bool{}
	now, idle := time.Now(), s.settings(ctx).archiveClosedAfter()
	for _, key := range s.retirableSupervisors(ctx, s.closedSupervisorLinks(now, idle)) {
		if took >= autoArchiveBatch || ctx.Err() != nil {
			break
		}
		row, err := s.agentArchiveTarget(ctx, key[0], key[1])
		if err != nil {
			continue
		}
		latestDone, stillClosed := s.closedSupervisorLinks(now, idle)[key]
		if !stillClosed || !canRetireSupervisor(row, latestDone) {
			continue
		}
		// An expired assignment cannot hold its question open and keep the supervisor from archiving.
		if s.endSessionCards(row.MachineID, row.SessionID) {
			row, err = s.agentArchiveTarget(ctx, key[0], key[1])
			latestDone, stillClosed = s.closedSupervisorLinks(now, idle)[key]
			if err != nil || !stillClosed || !canRetireSupervisor(row, latestDone) {
				continue
			}
		}
		if agentArchiveBusy(row) {
			continue
		}
		if err := s.noteAgentArchive(ctx, row, true); err != nil {
			s.logf("auto archive supervisor %s/%s: %v", row.MachineID, short(row.SessionID), err)
			break
		}
		took++
		changed[row.MachineID] = true
		s.logf("auto archive: archived closed supervisor session %s/%s", row.MachineID, short(row.SessionID))
	}
	for machine := range changed {
		s.publishList(machine)
	}
	return took
}

// archiveClosedSupervisorsSoon schedules a background archive pass when a to-do transitions to a terminal state.
func (s *Service) archiveClosedSupervisorsSoon(ctx context.Context) {
	if !s.fleetOn() {
		return
	}
	go s.archiveClosedSupervisors(context.WithoutCancel(ctx))
}
