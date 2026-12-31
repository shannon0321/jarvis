// Package runtime projects socket-owned sessions into Persona session rows.
package runtime

import (
	"cmp"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type Capabilities struct {
	Send, Steer, Interrupt, Modes, Model, Close, Rename, Rewind, Fork, QueueEdit, QueueSendNow bool
	ChildSessionRefs                                                                           bool
}

type Profile struct {
	Runtime, Agent, Label, AgyRuntime, SubagentSeparator string
	Caps                                                 Capabilities
	CodexThreads                                         map[string]string
	Daemon, Builtin                                      bool
	ConnectedAt                                          uint32
	ValidID, ValidPane, AgyStopped                       func(string) bool
	Now                                                  func() time.Time
}

// Normalize keeps the first valid row per session and projects the peer's capabilities.
// It reuses the input list and returns the runtime's separate pane claims.
func (p Profile) Normalize(list []proto.Session) ([]proto.Session, map[string]string) {
	rt, agent, label, caps, daemon := p.Runtime, p.Agent, p.Label, p.Caps, p.Daemon
	if agent == "" {
		agent = rt
	}
	if label == "" {
		label = rt
	}
	readOnly := ""
	if !caps.Send {
		readOnly = label + " 没有开放从手机发消息"
	}
	seen := make(map[string]bool, len(list))
	capsByValue := map[proto.SessionCapabilities]*proto.SessionCapabilities{}
	boolTrue, boolFalse := true, false
	capBool := func(v bool) *bool {
		if v {
			return &boolTrue
		}
		return &boolFalse
	}
	panes := map[string]string{}
	out := list[:0] // row i is written at or before i, after it was read
	for i := range list {
		s := &list[i]
		if !p.ValidID(s.SessionID) || seen[s.SessionID] {
			continue
		}
		seen[s.SessionID] = true
		s.MachineID, s.State, s.PendingInteractions = "", "", 0 // the hub's to fill
		// Started from Persona is the runtime's word for a session the hub started through it (Paseo keeps it on the
		// agent's label, #8130): it outlives a node restart in the middle of a start, which the manager then adopts
		// rather than starting a second agent (assistant/session_adopt.go). A daemon's sessions are another machine's
		// or another user's: never. The node's own record of a start says so too (decorateState).
		s.StartedByPersona = s.StartedByPersona && !daemon
		s.Assistant = false
		// Of the hierarchy (AGENTS/protocol/protocol.md "Session hierarchy") the runtime says when the session began
		// (started_at); what it folds under and the rollup are the manager's, the parent a blocked child asks for the
		// node's (below), from what a daemon's own node named (daemons.go) when the row names no other.
		asking := s.AskingParentSessionID()
		s.SetFold("", "", "", nil)
		if s.Agent == "" {
			s.Agent = agent
		}
		agy := rt == p.AgyRuntime && s.Agent == "agy" && !daemon
		if agy && p.AgyStopped(s.Status) {
			s.Background = nil
		}
		if p.Builtin && s.Status == proto.StatusOffline {
			// An offline built-in session has no live process; clear stale work fields an older runner left behind
			// so ownership and quiet handovers never treat a dead process as at work.
			s.Background, s.BackgroundWorking = nil, false
			if s.Compaction != nil && s.Compaction.State == proto.CompactionRunning {
				s.Compaction = nil
			}
			for j := range s.Subagents {
				if s.Subagents[j].Running {
					subs := make([]proto.Subagent, len(s.Subagents))
					copy(subs, s.Subagents)
					for k := j; k < len(subs); k++ {
						if subs[k].Running {
							subs[k].Running, subs[k].Status = false, proto.SubagentStatusCancelled
						}
					}
					s.Subagents = subs
					break
				}
			}
		}
		if s.AgentLabel == "" && (s.Agent == rt || (agent != "" && s.Agent == agent && agent != "claude") || daemon && s.Agent != "claude") {
			// The runtime runs its own agent (DSH, opencode-<pid>): the apps call it by the runtime's name. A daemon is called by the
			// name its config gives, whatever agent it runs (a platform running DSH), unless that is Claude Code.
			s.AgentLabel = label
		}
		if s.SpaceKind == "" {
			s.SpaceKind = rt
		}
		// The source fields Codex app-server sessions use too (AGENTS/protocol/protocol.md "Codex sources and capabilities"): the apps gate
		// sending, interrupting, answering cards and every terminal control on capabilities, the hub guards sends.
		// What a runtime declared, never more: no terminal, no attach, cards always answerable (they are its own asks).
		s.SourceKind, s.SourceInstanceID, s.SourceThreadID, s.ParentThreadID = proto.SourceRuntime, rt, p.CodexThreads[s.SessionID], ""
		s.Host = ""
		coordinated := s.ProjectChild()
		s.SetAskingParentSessionID("")
		// Rename and rewind (#6294) are for the runtime's own top-level sessions, not a sub-Agent's row: a "<session>@<id>"
		// is an agent inside a session, not one the runtime lists, and a session another one started folds under it.
		sub := s.IsSubagent || strings.Contains(s.SessionID, p.SubagentSeparator)
		// A row may narrow what the runtime declared for its own session: its rewind, its modes and its model (what the
		// agent behind it can do: Paseo's providers differ, and Paseo changes nothing of an agent it keeps archived,
		// #8133). Only a row may offer to restore the files with a rewind. A row that says nothing keeps what the runtime
		// declared (an older bridge's rows).
		var own proto.SessionCapabilities
		if s.Capabilities != nil {
			own = *s.Capabilities
		}
		keeps := func(c *bool) bool { return c == nil || *c }
		rewind := caps.Rewind && !sub && keeps(own.Rewind)
		rewindCode := rewind && own.RewindCode != nil && *own.RewindCode
		// The efforts a row lists are what session.modes takes for it (Session.Efforts): none where the node refuses
		// session.modes (runtimes_calls.go) or the row takes its modes away.
		modes := caps.Modes && keeps(own.Modes) && !strings.Contains(s.SessionID, p.SubagentSeparator)
		if !modes {
			s.Efforts = nil
		}
		// Older clients interpret this bit as a bundled permission picker. Declared permission lists are independent.
		legacyIndicator := modes && Modes(caps.Modes, rt, agent, *s, p.SubagentSeparator)
		if own.Harness != nil && own.Harness.LivePermissionSwitch != nil {
			legacyIndicator = false
		}
		permissionModes := own.PermissionModes
		if !modes || legacyIndicator {
			permissionModes = 0
		}
		rowCaps := proto.SessionCapabilities{Read: true, Send: caps.Send, Interrupt: caps.Interrupt, Approve: true,
			Close: capBool(caps.Close), Rename: capBool(caps.Rename && !sub), Modes: capBool(legacyIndicator),
			Rewind: capBool(rewind), RewindCode: capBool(rewindCode), Fork: caps.Fork && !sub && own.Fork,
			QueueEdit: capBool(caps.QueueEdit && !sub), QueueSendNow: capBool(caps.QueueSendNow && !sub),
			Model:           capBool(caps.Modes && caps.Model && keeps(own.Model) && !strings.Contains(s.SessionID, p.SubagentSeparator)),
			PermissionModes: permissionModes, RuntimeReadyAt: p.ConnectedAt}
		if p.Builtin && s.Status == proto.StatusOffline && own.StopCause == proto.StopIdle {
			rowCaps.StopCause = proto.StopIdle
		}
		if p.Builtin {
			rowCaps.TurnReceipts = own.TurnReceipts
		}
		rowCaps.Harness = own.Harness
		rowCaps.NativeSteer = caps.Send && caps.Steer && !sub && !s.Archived
		if rowCaps.NativeSteer && own.Harness != nil {
			descriptor := *own.Harness
			descriptor.SendWhileBusy = proto.SendWhileBusyNativeSteer
			rowCaps.Harness = &descriptor
		}
		if s.Capabilities = capsByValue[rowCaps]; s.Capabilities == nil {
			s.Capabilities = new(proto.SessionCapabilities)
			*s.Capabilities = rowCaps
			capsByValue[rowCaps] = s.Capabilities
		}
		s.ReadOnlyReason, s.Attached, s.CodexRoute, s.CodexRouteNote = readOnly, false, "", ""
		if agy && s.Archived {
			s.Capabilities = &proto.SessionCapabilities{Read: true, TurnReceipts: rowCaps.TurnReceipts}
			s.ReadOnlyReason = i18n.T(i18n.Default, "rpc-errors.agy_archived")
		}
		// The pane is the engine's to show (pi.go joins it with the engine's pane), not part of the runtime's row.
		if s.PaneID != "" && p.ValidPane(s.PaneID) {
			panes[s.SessionID] = s.PaneID
		}
		// A runtime's workspace_id is no workspace the apps know, and would only keep them from placing the session by
		// its folder.
		s.PaneID, s.TabID, s.WorkspaceID = "", "", ""
		switch s.Status {
		case proto.StatusWorking, proto.StatusDone, proto.StatusIdle, proto.StatusOffline:
		case proto.StatusBlocked:
			if coordinated {
				break // The coordinator owns this interaction.
			}
			// A session another one started (is_subagent, parent_session_id) that waits for the user is a row of its
			// own while it does (#4494): the apps that fold every child away (iOS, Android, older web) leave out no
			// session that needs the user, whichever rows they count. Its parent is named again once it was answered.
			// Meanwhile asking_parent_session_id names it (#5120): the apps that show children as cards in their
			// parent's chat keep the card, and its question, there.
			parent := s.ParentSessionID
			if parent == "" && s.RootSessionID != s.SessionID {
				parent = s.RootSessionID
			}
			s.SetAskingParentSessionID(cmp.Or(parent, asking))
			s.IsSubagent, s.ParentSessionID, s.RootSessionID = false, "", ""
		default:
			s.Status = proto.StatusUnknown
		}
		if s.Title == "" && s.Cwd != "" {
			s.Title = filepath.Base(s.Cwd)
		}
		if s.UpdatedAt.IsZero() {
			s.UpdatedAt = p.Now().UTC()
		}
		s.UpdatedAt = s.UpdatedAt.UTC()
		if bd := s.ContextBreakdown().Sanitized(); bd != nil {
			if bd.Free == nil && s.ContextWindow > 0 && s.ContextTokens > 0 {
				bd.Free = proto.Int(max(int(s.ContextWindow)-int(s.ContextTokens), 0))
			}
			s.SetContextBreakdown(bd)
		} else if s.ContextBreakdown() != nil {
			s.SetContextBreakdown(nil)
		}
		p.projectWork(s, agy || (p.Builtin && !daemon))
		turnmodel.ApplyContext(s)
		out = append(out, *s)
	}
	clear(list[len(out):]) // the rows left out hold no strings
	return out, panes
}

// SameRow reports that a runtime lists a session as it did before. The time is left out: Normalize stamps a row that
// names none with the time it was listed.
func SameRow(a, b proto.Session) bool {
	a.UpdatedAt, b.UpdatedAt = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

// runtimeModes is a runtime row's modes capability, the apps' Claude Code chips: the runtime declared caps.modes (the
// node refuses session.modes otherwise, runtimes_calls.go), the row is not a subagent's, and its agent takes Claude
// Code's modes (claude) or is the runtime's own (agy).
func Modes(declared bool, rt, rtAgent string, s proto.Session, separator string) bool {
	own := s.Agent == rt || (rtAgent != "" && s.Agent == rtAgent)
	return declared && !strings.Contains(s.SessionID, separator) && (s.Agent == "claude" || own)
}

// MarkInputAccepted returns an updated snapshot until the runtime lists the new turn.
func MarkInputAccepted(rows []proto.Session, id string, before *proto.Session, at time.Time) []proto.Session {
	for index := range rows {
		row := &rows[index]
		if row.SessionID != id || row.Status == proto.StatusBlocked {
			continue
		}
		if before != nil && (row.Status != before.Status || row.Rev != before.Rev || row.TurnError != before.TurnError || !row.UpdatedAt.Equal(before.UpdatedAt)) {
			return rows
		}
		next := slices.Clone(rows)
		next[index].Status, next[index].UpdatedAt = proto.StatusWorking, at
		return next
	}
	return rows
}
