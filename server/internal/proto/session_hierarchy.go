package proto

import (
	"slices"
	"strings"
	"time"
)

// SessionHierarchy is a Session's place among the sessions that started one another (AGENTS/protocol/protocol.md
// "Session hierarchy"), when it began, its completed task ownership, recent command outcomes, and rare lifecycle
// metadata. Each member is a top-level wire key. A Session holds it by pointer (Session.Hierarchy, nil when every
// member is empty): these sparse fields inline would take every row past its size class (TestSessionFitsItsSizeClass).
// The Deleted flag describes no ancestry; it shares this storage to preserve the allocation budget for ordinary rows.
type SessionHierarchy struct {
	// OnDemand excludes unseen rows from delta snapshots. ChildOnly keeps a worker
	// accessible by parent and ID without an independent root listing.
	OnDemand  *bool `json:"on_demand,omitempty"`
	ChildOnly *bool `json:"child_only,omitempty"`
	// HiddenByDirectory is manager-owned visibility, not collection or archive state.
	HiddenByDirectory bool `json:"hidden_by_directory,omitempty"`
	// CompletedTodo is display-only task ownership. Keep this sparse reference out of every Session's hot row.
	CompletedTodo *TodoRef `json:"completed_todo,omitempty"`
	// TodoRole marks a session's supervision role ("leader" for a to-do's supervisor Agent, including historical ones).
	TodoRole string `json:"todo_role,omitempty"`
	// ParentAgentID is the session on the same machine a side session was started from (AGENTS/protocol/protocol.md
	// "Session hierarchy"). Unlike parent_session_id it makes no child: the session keeps its own state, sends and
	// unread, and is no subagent. The manager folds it under that session's topmost listed row as a side session
	// (FoldedAsSide, #7944). Set by the node: a Claude desktop app's side session names the session it was started from,
	// while that one is listed too (nodes older than this one, #5935).
	ParentAgentID string `json:"parent_agent_id,omitempty"`
	// StartedAt is when the session began: its transcript's first line, a runtime's created time. Set by the node where
	// it knows it (Codex rollouts, runtime rows); zero when it does not.
	StartedAt time.Time `json:"started_at,omitzero"`
	// CreationID correlates an assistant-dispatched start with its pre-created to-do, including when the start's answer is
	// lost. Empty for manually opened and older sessions (#5732). Set by the node from its persisted creation record.
	CreationID string `json:"creation_id,omitempty"`
	// AskingParentSessionID names the parent of a runtime child that waits for the user (status blocked). Such a row
	// has is_subagent, parent_session_id and root_session_id cleared, so that apps which fold every child under its
	// parent still list it while it needs the user (#4494); this keeps its parent known to those that fold it as a card
	// in the parent's chat. Set by the node.
	AskingParentSessionID string `json:"asking_parent_session_id,omitempty"`
	// FoldedUnder is the listed session on the same machine this child folds under: its topmost listed ancestor. Set by
	// the manager (foldSessions, assistant/fleet_fold.go); empty for a session that is not a child, an orphan and a
	// member of a cycle.
	FoldedUnder string `json:"folded_under,omitempty"`
	// FoldedAs says why a row that is no child folds under FoldedUnder: FoldedAsWorker for a worker of a tab's lead
	// (#5180), FoldedAsSide for a side session (#7944). Set by the manager beside FoldedUnder; empty for a child, whose
	// own fields say why.
	FoldedAs string `json:"folded_as,omitempty"`
	// FoldedSide is the nearest side session a folded row belongs to when it folds through one and is not itself that
	// side (a side's own Codex children): its card and child card belong to that side's chat, not FoldedUnder's (#7944).
	// Set by the manager beside FoldedUnder.
	FoldedSide string `json:"folded_side,omitempty"`
	// Children counts the sessions folded under this one, all depths, by their own states. Set by the manager on the
	// topmost listed ancestor only.
	Children *SessionChildren `json:"children,omitempty"`
	// EngineHistory is the conversation's earlier stretches, oldest first, when it moved between Claude Code and Codex
	// (#5054, AGENTS/protocol/protocol.md "Switching a running Agent to another engine"): the session that ran each and
	// when it was switched away from. Only the session running the conversation now carries it; the sessions it names
	// are left out of the machine's list (one conversation, one row), and their transcripts stay readable and resumable.
	// A session may be named more than once (switched back to and away again), each time for another stretch. Set by
	// the node.
	EngineHistory []EngineLeg `json:"engine_history,omitempty"`
	// Aliases are the other session ids its machine knows this row's conversation by, none of which it lists beside it
	// (one conversation, one row): the Claude session holding the conversation of a runtime's session listed under an
	// id of its own, and the sessions that one was forked from, newest first (docs/integrations/paseo.md "Session
	// IDs", #8131); the transcripts a Claude desktop app session went on from, newest first, on the row of the one it
	// runs now (#14394). The manager shows no archive record under one of them: the conversation was listed under it
	// once, and its archived row repeated the row listed now. Set by the node.
	Aliases []string `json:"aliases,omitempty"`
	// BackgroundEnded retains recent shell / Monitor outcomes separately from Session.Background, so older clients keep
	// counting only running work. Oldest first, at most eight; the node lists entries from the last day. Sparse storage
	// keeps ordinary Session rows in their allocation size class.
	BackgroundEnded []BackgroundTask `json:"background_ended,omitempty"`
	// ContextBreakdown splits current context window occupancy by category with an exact/estimated honesty marker.
	// Stored here so ordinary Session rows stay inside their 1,536-byte allocation size class; encoded as a top-level
	// "context_breakdown" wire key.
	ContextBreakdown       *ContextBreakdown `json:"context_breakdown,omitempty"`
	ExplicitArchiveRestore bool              `json:"explicit_archive_restore,omitempty"`
	Deleted                bool              `json:"deleted,omitempty"` // Permanent manager tombstone; use Session.IsDeleted/SetDeleted.
}

// ContextBreakdown returns the session's structured context window breakdown, or nil when unavailable.
// Shared with the row's other copies: not to be modified in place.
func (s *Session) ContextBreakdown() *ContextBreakdown {
	if s.Hierarchy == nil {
		return nil
	}
	return s.Hierarchy.ContextBreakdown
}

// SetContextBreakdown replaces the session's context breakdown without changing other copies of the row.
func (s *Session) SetContextBreakdown(b *ContextBreakdown) {
	if s.ContextBreakdown().Equal(b) {
		return
	}
	h := s.hierarchy()
	h.ContextBreakdown = b.Clone()
	s.setHierarchy(h)
}

// BackgroundEnded returns recent shell / Monitor outcomes, oldest first; nil when none are retained.
// Shared with the row's other copies: not to be changed.
func (s *Session) BackgroundEnded() []BackgroundTask {
	if s.Hierarchy == nil {
		return nil
	}
	return s.Hierarchy.BackgroundEnded
}

// SetBackgroundEnded replaces the retained command outcomes without changing other copies of the row.
func (s *Session) SetBackgroundEnded(tasks []BackgroundTask) {
	if len(tasks) == 0 && len(s.BackgroundEnded()) == 0 {
		return
	}
	h := s.hierarchy()
	h.BackgroundEnded = slices.Clone(tasks)
	s.setHierarchy(h)
}

// EngineLeg is one earlier stretch of a conversation (SessionHierarchy.EngineHistory): the session that ran it, its
// engine ("claude" or "codex"), and when the conversation was switched away from it. The stretch began when the one
// before it ended (the first: when its session began).
type EngineLeg struct {
	SessionID string    `json:"session_id"`
	Agent     string    `json:"agent"`
	Until     time.Time `json:"until"`
}

// SameEngineHistory: a and b name the same stretches.
func SameEngineHistory(a, b []EngineLeg) bool {
	return slices.EqualFunc(a, b, func(x, y EngineLeg) bool {
		return x.SessionID == y.SessionID && x.Agent == y.Agent && x.Until.Equal(y.Until)
	})
}

// FoldedAsWorker is SessionHierarchy.FoldedAs for a worker of a tab team: another running Agent in the tab whose first
// pane runs the lead it folds under (AGENTS/protocol/protocol.md "Session hierarchy", #5180).
const FoldedAsWorker = "worker"

// TodoRoleLeader marks a session that supervises a to-do (task leader / auto-supervisor), not a regular working Agent.
const TodoRoleLeader = "leader"

// FoldedAsSide is SessionHierarchy.FoldedAs for a side session (a Claude desktop app's side chat, /btw question or
// spawned session, parent_agent_id): its own step up is a side link, and it lives in the chat of the row it folds under
// (AGENTS/protocol/protocol.md "Session hierarchy", #7944).
const FoldedAsSide = "side"

// SessionChildren is the rollup a parent row carries of the children folded under it (SessionHierarchy.Children).
type SessionChildren struct {
	Total    int `json:"total"`
	Working  int `json:"working,omitempty"`
	NeedsYou int `json:"needs_you,omitempty"`
	// Workers is how many of them are the row's tab workers (folded_as "worker"), counted in Total too.
	Workers int `json:"workers,omitempty"`
	// Sides is how many of them are side sessions (folded_as "side"), counted in Total too; SidesWorking,
	// SidesNeedsYou and SidesUnread count those sides by their own states (#7944).
	Sides         int `json:"sides,omitempty"`
	SidesWorking  int `json:"sides_working,omitempty"`
	SidesNeedsYou int `json:"sides_needs_you,omitempty"`
	SidesUnread   int `json:"sides_unread,omitempty"`
}

func (h *SessionHierarchy) empty() bool {
	return h.OnDemand == nil && h.ChildOnly == nil && !h.HiddenByDirectory && h.ParentAgentID == "" && h.StartedAt.IsZero() && h.CreationID == "" && h.AskingParentSessionID == "" && h.FoldedUnder == "" && h.FoldedAs == "" &&
		h.FoldedSide == "" &&
		h.Children == nil && len(h.EngineHistory) == 0 && h.CompletedTodo == nil && h.TodoRole == "" && len(h.Aliases) == 0 &&
		len(h.BackgroundEnded) == 0 && h.ContextBreakdown == nil && !h.Deleted && !h.ExplicitArchiveRestore
}

// OnDemand identifies rows fetched by request on the sessions_delta channel.
// A retained list can predate the declaration.
func (s *Session) OnDemand() bool {
	if h := s.Hierarchy; h != nil && h.OnDemand != nil {
		return *h.OnDemand
	}
	return s.LegacyOnDemand()
}

// LegacyOnDemand identifies inventory a delta reader can fetch without sessions_on_demand_v1.
func (s *Session) LegacyOnDemand() bool {
	return s.SourceKind == "codex_history"
}

// ProjectHistory preserves the source declaration across manager projections.
func (s *Session) ProjectHistory() {
	if s.OnDemand() {
		s.SetOnDemand(true)
	}
}

func (s *Session) coordinatorRuntime() bool {
	return s.SourceKind == SourceRuntime && s.SourceInstanceID == "agy"
}

// ChildOnly reports whether the coordinator owns this worker's interactions.
// The reserved title is evidence only on legacy companion rows without a user title or a direct question.
func (s *Session) ChildOnly() bool {
	if h := s.Hierarchy; h != nil && h.ChildOnly != nil {
		return *h.ChildOnly
	}
	if !s.coordinatorRuntime() || s.AskingParentSessionID() != "" {
		return false
	}
	if s.IsSubagent || (s.ParentSessionID != "" && s.ParentSessionID != s.SessionID) ||
		(s.RootSessionID != "" && s.RootSessionID != s.SessionID) {
		return true
	}
	role, named := strings.CutPrefix(strings.TrimSpace(s.Title), "Swarm Worker (")
	role, closed := strings.CutSuffix(role, ")")
	return !s.TitleManual && s.TitleSource != TitleSourceManual && named && closed && strings.TrimSpace(role) != ""
}

// ProjectChild pins the interaction owner before a display title can replace
// the source title. Explicit false keeps a renamed coordinator independent.
func (s *Session) ProjectChild() bool {
	child := s.ChildOnly()
	if s.coordinatorRuntime() {
		s.SetChildOnly(child)
	}
	if child {
		s.IsSubagent = true
	}
	return child
}

// SetOnDemand declares delta eligibility without changing shared row metadata.
func (s *Session) SetOnDemand(v bool) {
	if h := s.Hierarchy; h != nil && h.OnDemand != nil && *h.OnDemand == v {
		return
	}
	h := s.hierarchy()
	h.OnDemand = Bool(v)
	s.setHierarchy(h)
}

// SetChildOnly declares coordinator ownership independently of the displayed title.
func (s *Session) SetChildOnly(v bool) {
	if h := s.Hierarchy; h != nil && h.ChildOnly != nil && *h.ChildOnly == v {
		return
	}
	h := s.hierarchy()
	h.ChildOnly = Bool(v)
	s.setHierarchy(h)
}

// HiddenByDirectory reports the manager's directory visibility without growing every session row.
func (s *Session) HiddenByDirectory() bool {
	return s.Hierarchy != nil && s.Hierarchy.HiddenByDirectory
}

// SetHiddenByDirectory preserves sparse metadata shared by session copies.
func (s *Session) SetHiddenByDirectory(hidden bool) {
	if s.HiddenByDirectory() == hidden {
		return
	}
	h := s.hierarchy()
	h.HiddenByDirectory = hidden
	s.setHierarchy(h)
}

// CompletedTodo is the last completed association for navigation, never active work.
func (s *Session) CompletedTodo() *TodoRef {
	if s.Hierarchy == nil {
		return nil
	}
	return s.Hierarchy.CompletedTodo
}

// SetCompletedTodo preserves the copy-on-write sparse metadata shared by session copies.
func (s *Session) SetCompletedTodo(todo *TodoRef) {
	if s.CompletedTodo() == todo {
		return
	}
	h := s.hierarchy()
	h.CompletedTodo = todo
	s.setHierarchy(h)
}

// TodoRole returns the session's supervision role ("leader" for a to-do supervisor Agent, "" otherwise).
func (s *Session) TodoRole() string {
	if s.Hierarchy == nil {
		return ""
	}
	return s.Hierarchy.TodoRole
}

// SetTodoRole preserves the copy-on-write sparse metadata shared by session copies.
func (s *Session) SetTodoRole(role string) {
	if s.TodoRole() == role {
		return
	}
	h := s.hierarchy()
	h.TodoRole = role
	s.setHierarchy(h)
}

// IsSupervisor reports whether the session is a to-do supervisor Agent (todo_role == "leader").
func (s *Session) IsSupervisor() bool {
	return s.TodoRole() == TodoRoleLeader
}

// hierarchy is a copy of s's hierarchy to change, its children copied too: the one s holds is shared.
func (s *Session) hierarchy() SessionHierarchy {
	if s.Hierarchy == nil {
		return SessionHierarchy{}
	}
	h := *s.Hierarchy
	if h.OnDemand != nil {
		h.OnDemand = Bool(*h.OnDemand)
	}
	if h.ChildOnly != nil {
		h.ChildOnly = Bool(*h.ChildOnly)
	}
	if h.Children != nil {
		c := *h.Children
		h.Children = &c
	}
	h.EngineHistory = slices.Clone(h.EngineHistory)
	h.Aliases = slices.Clone(h.Aliases)
	h.BackgroundEnded = slices.Clone(h.BackgroundEnded)
	h.ContextBreakdown = h.ContextBreakdown.Clone()
	return h
}

// setHierarchy makes h the session's, nil when it is empty.
func (s *Session) setHierarchy(h SessionHierarchy) {
	if h.empty() {
		s.Hierarchy = nil
		return
	}
	s.Hierarchy = &h
}

// ExplicitArchiveRestore distinguishes a restore request from new transcript activity.
func (s *Session) ExplicitArchiveRestore() bool {
	return s.Hierarchy != nil && s.Hierarchy.ExplicitArchiveRestore
}

func (s *Session) SetExplicitArchiveRestore(restored bool) {
	if s.ExplicitArchiveRestore() == restored {
		return
	}
	h := s.hierarchy()
	h.ExplicitArchiveRestore = restored
	s.setHierarchy(h)
}

// IsDeleted reports the permanent manager tombstone. Ordinary rows allocate no lifecycle metadata.
func (s *Session) IsDeleted() bool { return s.Hierarchy != nil && s.Hierarchy.Deleted }

// SetDeleted uses copy-on-write, like the other rare fields: copies of a
// Session share Hierarchy, so changing one must never change another.
func (s *Session) SetDeleted(deleted bool) {
	if s.IsDeleted() == deleted {
		return
	}
	h := s.hierarchy()
	h.Deleted = deleted
	s.setHierarchy(h)
}

// ParentAgentID is the session this one is drawn under while staying its own (SessionHierarchy.ParentAgentID); "" when
// none.
func (s *Session) ParentAgentID() string {
	if s.Hierarchy == nil {
		return ""
	}
	return s.Hierarchy.ParentAgentID
}

// SetParentAgentID sets the session this one is drawn under ("" for none), with no new hierarchy when it already is.
func (s *Session) SetParentAgentID(id string) {
	if s.ParentAgentID() == id {
		return
	}
	h := s.hierarchy()
	h.ParentAgentID = id
	s.setHierarchy(h)
}

// StartedAt is when the session began (SessionHierarchy.StartedAt); zero when not known.
func (s *Session) StartedAt() time.Time {
	if s.Hierarchy == nil {
		return time.Time{}
	}
	return s.Hierarchy.StartedAt
}

// CreationID is the identity the node recorded for an assistant-dispatched start; "" for any other session.
func (s *Session) CreationID() string {
	if s.Hierarchy == nil {
		return ""
	}
	return s.Hierarchy.CreationID
}

// SetCreationID records an assistant-dispatched start's identity ("" when there is none).
func (s *Session) SetCreationID(id string) {
	if s.CreationID() == id {
		return
	}
	h := s.hierarchy()
	h.CreationID = id
	s.setHierarchy(h)
}

// AskingParentSessionID is the parent of a blocked runtime child (SessionHierarchy.AskingParentSessionID).
func (s *Session) AskingParentSessionID() string {
	if s.Hierarchy == nil {
		return ""
	}
	return s.Hierarchy.AskingParentSessionID
}

// FoldedUnder is the listed session this one folds under (SessionHierarchy.FoldedUnder); "" when none.
func (s *Session) FoldedUnder() string {
	if s.Hierarchy == nil {
		return ""
	}
	return s.Hierarchy.FoldedUnder
}

// FoldedAs says why this row folds under FoldedUnder when it is no child (SessionHierarchy.FoldedAs); "" otherwise.
func (s *Session) FoldedAs() string {
	if s.Hierarchy == nil {
		return ""
	}
	return s.Hierarchy.FoldedAs
}

// FoldedSide is the side session this folded row belongs to when it is not that side (SessionHierarchy.FoldedSide);
// "" when none.
func (s *Session) FoldedSide() string {
	if s.Hierarchy == nil {
		return ""
	}
	return s.Hierarchy.FoldedSide
}

// Children is the rollup of the sessions folded under this one; the zero value when none are.
func (s *Session) Children() SessionChildren {
	if s.Hierarchy == nil || s.Hierarchy.Children == nil {
		return SessionChildren{}
	}
	return *s.Hierarchy.Children
}

// EngineHistory is the conversation's earlier stretches this session continues (SessionHierarchy.EngineHistory),
// oldest first; nil when it never moved between engines. Shared with the row's other copies: not to be changed.
func (s *Session) EngineHistory() []EngineLeg {
	if s.Hierarchy == nil {
		return nil
	}
	return s.Hierarchy.EngineHistory
}

// SetEngineHistory sets the conversation's earlier stretches (nil: none), with no new hierarchy when it already has
// them.
func (s *Session) SetEngineHistory(legs []EngineLeg) {
	if SameEngineHistory(s.EngineHistory(), legs) {
		return
	}
	h := s.hierarchy()
	h.EngineHistory = slices.Clone(legs)
	s.setHierarchy(h)
}

// ConversationID stays the same when a conversation moves between listings.
// Antigravity pane rows advertise the conversation's ID as their first alias.
func (s Session) ConversationID() string {
	if aliases := s.Aliases(); s.Agent == "agy" && s.PaneID != "" && len(aliases) > 0 {
		return aliases[0]
	}
	return s.SessionID
}

// Aliases are the other session ids the row's conversation is known by on its machine (SessionHierarchy.Aliases);
// nil when none. Shared with the row's other copies: not to be changed.
func (s *Session) Aliases() []string {
	if s.Hierarchy == nil {
		return nil
	}
	return s.Hierarchy.Aliases
}

// SetAliases sets the other ids the row's conversation is known by (nil: none), with no new hierarchy when it already
// has them.
func (s *Session) SetAliases(ids []string) {
	if slices.Equal(s.Aliases(), ids) {
		return
	}
	h := s.hierarchy()
	h.Aliases = slices.Clone(ids)
	s.setHierarchy(h)
}

// SetStartedAt sets when the session began (zero: not known), with no new hierarchy when it is already so.
func (s *Session) SetStartedAt(t time.Time) {
	if s.StartedAt().Equal(t) && s.StartedAt().Location() == t.Location() {
		return
	}
	h := s.hierarchy()
	h.StartedAt = t
	s.setHierarchy(h)
}

// SetAskingParentSessionID sets the parent a blocked runtime child names ("" for none).
func (s *Session) SetAskingParentSessionID(id string) {
	if s.AskingParentSessionID() == id {
		return
	}
	h := s.hierarchy()
	h.AskingParentSessionID = id
	s.setHierarchy(h)
}

// SetFold sets what folding says of the session: the session it folds under ("" for none), why when it is no child
// (as: FoldedAsWorker or FoldedAsSide, "" for none), the side session it belongs to when it is not that side (side, ""
// for none) and the rollup of those folded under it (nil for none). Nothing new is made when the session already says
// so.
func (s *Session) SetFold(under, as, side string, children *SessionChildren) {
	cur := s.Hierarchy
	if cur == nil && under == "" && as == "" && side == "" && children == nil {
		return
	}
	if cur != nil && cur.FoldedUnder == under && cur.FoldedAs == as && cur.FoldedSide == side &&
		(cur.Children == nil) == (children == nil) && (children == nil || *cur.Children == *children) {
		return
	}
	h := s.hierarchy()
	h.FoldedUnder, h.FoldedAs, h.FoldedSide = under, as, side
	h.Children = nil
	if children != nil {
		c := *children
		h.Children = &c
	}
	s.setHierarchy(h)
}

// IsChild says whether the session was started by another one, as the hierarchy reads it: a subagent, a session that
// names its parent (also while it waits for the user, AskingParentSessionID) or a root other than itself.
func (s *Session) IsChild() bool {
	return s.IsSubagent || s.ParentSessionID != "" || s.AskingParentSessionID() != "" ||
		(s.RootSessionID != "" && s.RootSessionID != s.SessionID)
}

// FoldedState is the state a row shows with its folded children (AGENTS/protocol/protocol.md "Session hierarchy"): it
// needs the user when it or one of them does; it works when one of them works, unless it has a result not looked at
// yet or awaits the user's reply; it is unread when one of its side sessions is and it does not work itself (sides
// only: a Codex child's or a worker's result is its parent's to report, #7944); otherwise its own.
func (s *Session) FoldedState() string {
	c := s.Children()
	switch {
	case s.State == StateNeedsYou || c.NeedsYou > 0:
		return StateNeedsYou
	case c.Working > 0 && s.State != StateUnread && !(s.State == StateIdle && s.AwaitsReply):
		return StateWorking
	case c.SidesUnread > 0 && s.State != StateWorking:
		return StateUnread
	}
	return s.State
}
