package assistant

import (
	"context"
	"time"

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
// conversation; a reviewer or supervisor; a subagent's row; a session another tool owns (its archive would also move it in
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
// was done, and which sessions belong to reviewers or supervisors.
type sessionLinks struct {
	open      map[[2]string]bool
	done      map[[2]string]time.Time
	protected map[[2]string]bool
}

// link is what the to-dos say of machine's session.
func (l sessionLinks) link(machine, session string) (open, onTodo, protected bool, lastDone time.Time) {
	key := [2]string{machine, session}
	lastDone, onTodo = l.done[key]
	return l.open[key], onTodo || l.open[key], l.protected[key], lastDone
}

// sessionLinks reads the to-dos' links. A link that was released or dismissed no longer holds its session for an open
// to-do; for a done one it still dates the session's last use.
func (s *Service) sessionLinks() sessionLinks {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	l := sessionLinks{open: map[[2]string]bool{}, done: map[[2]string]time.Time{}, protected: map[[2]string]bool{}}
	for _, t := range todoRead.Entries() {
		if t.DoneAt == nil && t.Supervision != nil {
			if machine, sid, ok := parseLeaderRef(t.Supervision.Supervisor); ok {
				l.open[[2]string{machine, sid}] = true
			}
		}
		for _, a := range t.Agents {
			key := [2]string{a.MachineID, a.SessionID}
			if a.Source == sourceReview || a.Source == sourceLeader {
				l.protected[key] = true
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
func autoArchivable(c proto.Session, now time.Time, idle time.Duration, onOpenTodo, onTodo, protected bool, lastDone time.Time) bool {
	switch {
	case idle <= 0 || c.Archived || onOpenTodo || protected:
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
			open, onTodo, protected, lastDone := links.link(d.ID, c.SessionID)
			if autoArchivable(c, now, idle, open, onTodo, protected, lastDone) {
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
		open, onTodo, protected, lastDone := s.sessionLinks().link(key[0], key[1])
		if !autoArchivable(row, now, idle, open, onTodo, protected, lastDone) {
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
