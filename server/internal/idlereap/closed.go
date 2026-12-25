package idlereap

import (
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The Agents of closed to-dos. Once a to-do is done or cancelled, the manager stops the Agent processes Persona
// started for it that have stayed still long enough with nothing going on (no turn, question, queued message,
// background shell, subagent, /loop or served port: the caller's reading of busy). Only the process goes: the
// conversation, its transcript and its terminal stay, and the next message to it resumes it. This file holds the
// owner's policy for that pass and what the pass remembers between its runs.

// MaxClosedTodoMinutes bounds the owner's setting: a week.
const MaxClosedTodoMinutes = 7 * 24 * 60

// ClosedTodo is the owner's policy for the Agents of closed to-dos.
type ClosedTodo struct {
	// On: the pass stops such Agents at all. Off, it still watches them, so what it saw holds when it is on again.
	On bool
	// Idle is how long an Agent must have been still, since its to-do closed and since its last step, first.
	Idle time.Duration
	// Every: the Agents of every closed to-do, not only of those opened from an assistant conversation.
	Every bool
}

// ClosedTodoPolicy reads the owner's setting, in minutes: nil keeps the built-in pass (fallback, to-dos opened from
// an assistant conversation only), 0 turns it off, a positive value covers the Agents of every closed to-do.
func ClosedTodoPolicy(minutes *int, fallback time.Duration) ClosedTodo {
	switch {
	case minutes == nil:
		return ClosedTodo{On: true, Idle: fallback}
	case *minutes <= 0:
		return ClosedTodo{}
	}
	return ClosedTodo{On: true, Idle: time.Duration(min(*minutes, MaxClosedTodoMinutes)) * time.Minute, Every: true}
}

// ValidClosedTodoMinutes says whether minutes may be stored: absent, or 0 to MaxClosedTodoMinutes.
func ValidClosedTodoMinutes(minutes *int) bool {
	return minutes == nil || *minutes >= 0 && *minutes <= MaxClosedTodoMinutes
}

// Covers says whether the policy watches the Agents of a to-do: closed, and opened from a conversation unless it
// covers every closed to-do.
func (p ClosedTodo) Covers(closed, fromConversation bool) bool {
	return closed && (fromConversation || p.Every)
}

// Audit is the reason a stop is logged with: the to-do, how long the Agent had been still (since the later of since
// and active) against the policy's idle time, and that nothing but the process goes.
func (p ClosedTodo) Audit(todo string, since, active, now time.Time) string {
	if active.After(since) {
		since = active
	}
	return fmt.Sprintf("closed to-do %s (idle %s, threshold %s; transcript kept, a message resumes it)", todo,
		now.Sub(since).Truncate(time.Second), p.Idle)
}

// Sightings is what the pass saw of each Agent since its to-do closed, by key. It is kept in memory across passes:
// a manager restart forgets it, and the first sight of a running Agent then only holds off its stop.
type Sightings[K comparable] map[K]Sighting

// Sighting is what the pass saw of one Agent since its to-do closed at Ended.
type Sighting struct {
	// Ended is the closing it is about: a to-do closed again later starts over.
	Ended time.Time
	// Running is when the pass first saw it running, zero while it is stopped: its stillness counts from no earlier,
	// so an Agent resumed with no message (its last step is old) is not stopped on the next pass.
	Running time.Time
	// Stopped: seen stopped since the to-do closed, or stopped by the pass.
	Stopped bool
	// LastStop is when the pass last confirmed a stop. A stale row older than it is retired for workspace cleanup;
	// newer activity is a resume and keeps the workspace open.
	LastStop time.Time
	// Resumed: running again after a stop. Someone brought it back on purpose (the owner's Resume, a message that
	// resumed it): the pass leaves it to the general idle rule.
	Resumed bool
}

// See notes the Agent at key, of a to-do closed at ended: starting while it is still launching (neither stopped nor
// running yet), else running or not. It answers what has been seen of it by now.
func (s Sightings[K]) See(key K, ended time.Time, starting, running bool, now time.Time) Sighting {
	w := s[key]
	if !w.Ended.Equal(ended) {
		w = Sighting{Ended: ended}
	}
	switch {
	case starting:
	case !running:
		w.Stopped, w.Running = true, time.Time{}
	default:
		if w.Stopped {
			w.Resumed = true
		}
		if w.Running.IsZero() {
			w.Running = now
		}
	}
	s[key] = w
	return w
}

// Stop notes that the pass stopped the Agent at key at now: running again before a pass sees it stopped is a resume
// all the same.
func (s Sightings[K]) Stop(key K, now time.Time) {
	w := s[key]
	w.Stopped, w.Running, w.LastStop = true, time.Time{}, now
	s[key] = w
}

// ManagedNative identifies a built-in session that supports an idle-only
// stop. An external runtime or transcript without a pane is never enough.
func ManagedNative(c proto.Session) bool {
	return c.SourceKind == proto.SourceRuntime && (c.ControllerDriven || c.RunnerDriven) && !c.RunnerStale &&
		c.StartedByPersona && !c.IsSubagent && !c.Assistant && !c.Archived &&
		(c.Agent == "codex" || c.Agent == "claude" || c.Agent == "agy")
}

// Running includes managed sessions that own a process without a terminal.
func Running(c proto.Session) bool {
	return c.Status != proto.StatusOffline && (c.PaneID != "" || ManagedNative(c))
}

// SessionRecovering reports whether c is still launching or recovering from a restart/interruption rather than having
// been deliberately stopped. Passing this as the starting/transitional flag to Sightings.See prevents transient
// interrupted/missing-pane rows after recovery from marking Stopped and later poisoning Resumed permanently.
func SessionRecovering(c proto.Session) bool {
	if c.Starting || c.Status == proto.StatusInterrupted {
		return true
	}
	if c.PaneID == "" && (c.Status == proto.StatusWorking || c.Status == proto.StatusUnknown) {
		return true
	}
	if c.PaneID == "" && c.Capabilities != nil {
		switch c.Capabilities.StopCause {
		case proto.StopRestart, proto.StopResumeFailed, proto.StopCompactFailed, proto.StopTransientError:
			return true
		}
	}
	return false
}

// SessionWorktreeIdle reports whether c is clearly stopped (not running, starting, working, unknown, or interrupted),
// so its closed task's isolated worktree may be considered for safe auto-reclaim.
func SessionWorktreeIdle(c proto.Session) bool {
	if c.Starting || c.PaneID != "" || Running(c) {
		return false
	}
	switch c.Status {
	case proto.StatusWorking, proto.StatusUnknown, proto.StatusInterrupted:
		return false
	}
	return true
}

// WorktreeGrace returns the idle grace period before a closed to-do's isolated worktree is checked for reclaim.
func WorktreeGrace(p ClosedTodo, fallback time.Duration) time.Duration {
	if p.On {
		return p.Idle
	}
	return fallback
}

// Refusal records a node's refusal to close an agent so it is not re-asked every minute while unchanged.
type Refusal struct {
	Updated, At time.Time
	Why         string
}

// Refusals tracks recent node refusals keyed by (machine, session).
type Refusals[K comparable] map[K]Refusal

// Skip reports whether key's previous refusal still stands for updated at now.
func (r Refusals[K]) Skip(key K, updated, now time.Time, retry time.Duration) bool {
	prev, ok := r[key]
	return ok && prev.Updated.Equal(updated) && now.Sub(prev.At) < retry
}

// Record stores a refusal and reports whether the reason is new.
func (r Refusals[K]) Record(key K, updated, now time.Time, why string) bool {
	prev, ok := r[key]
	r[key] = Refusal{Updated: updated, At: now, Why: why}
	return !ok || prev.Why != why
}
