package agents

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// a2aResolve is the session an Agent names, as its computer lists it now (#14395): ref itself when a row has its id,
// else the one row whose aliases name it. A row's aliases are the other ids its conversation went by on that computer,
// none of them listed (proto.Session.Aliases, set by the node). An Antigravity CLI conversation is listed under its
// terminal pane's row while a pane shows it and under its own id otherwise (node/agyaliases.go), so an address an Agent
// took from a quote or from a2a_sessions while one was listed still names the conversation once the other is. ref is
// left as it is when no row names it, when two rows do, and on a computer out of A2A scope: the checks that follow
// answer for it as before.
func (s *Domain) a2aResolve(ctx context.Context, cfg assistantwire.A2AConfig, ref Ref) Ref {
	if ref.Session == "" || !s.a2aMachineAllowed(ctx, cfg, ref.Machine) {
		return ref
	}
	if row, ok := s.a2aSessionRow(ctx, ref); ok {
		return Ref{Machine: ref.Machine, Session: row.SessionID}
	}
	return ref
}

// a2aSessionRow resolves public addresses and their public aliases.
func (s *Domain) a2aSessionRow(ctx context.Context, ref Ref) (proto.Session, bool) {
	if row, ok := s.nodes.Listed(ref); ok {
		return row, true
	}
	var found proto.Session
	ambiguous := false
	for _, row := range s.a2aSessionsOn(ctx, ref.Machine) {
		if row.SessionID == ref.Session {
			return row, true
		}
		if slices.Contains(row.Aliases(), ref.Session) {
			ambiguous = ambiguous || found.SessionID != "" && found.SessionID != row.SessionID
			found = row
		}
	}
	return found, !ambiguous && found.SessionID != ""
}

// CallerSession resolves a node-attested caller. A Codex history row can name the
// native thread, but it must not compete with the runtime that owns that thread.
func (s *Domain) CallerSession(ctx context.Context, ref Ref) (proto.Session, bool) {
	if !a2aValidID(ref.Session) {
		return proto.Session{}, false
	}
	exact, listed := s.nodes.Listed(ref)
	if listed && exact.SourceKind != "codex_history" {
		return exact, true
	}
	rows := s.a2aSessionsOn(ctx, ref.Machine)
	for _, row := range rows {
		if row.SessionID == ref.Session {
			if row.SourceKind != "codex_history" {
				return row, true
			}
			exact, listed = row, true
			break
		}
	}
	thread := ref.Session
	if exact.SourceThreadID != "" {
		thread = exact.SourceThreadID
	}
	var legacy []string
	if slices.ContainsFunc(rows, func(row proto.Session) bool {
		return managedCodexCaller(row) && row.SourceThreadID == ""
	}) {
		legacy = s.nodes.LegacyCodexSessions(ref.Machine, thread)
	}
	var found proto.Session
	best, ambiguous := 0, false
	for _, row := range rows {
		managed := managedCodexCaller(row)
		if managed && row.SourceThreadID == "" && slices.Contains(legacy, row.SessionID) {
			row.SourceThreadID = thread
		}
		if row.SourceThreadID != thread && !slices.Contains(row.Aliases(), ref.Session) {
			continue
		}
		if row.SourceKind == "codex_history" || row.Archived || row.IsDeleted() || row.IsSubagent || row.HiddenByDirectory() {
			continue
		}
		rank := 2
		if managed && a2aEnded(row) {
			rank = 0
			if s.visibility.OpenTodo(ctx, Ref{Machine: ref.Machine, Session: row.SessionID}) {
				rank = 1
			}
		}
		if rank > best {
			found, best, ambiguous = row, rank, false
		} else if rank == best && best != 0 && found.SessionID != row.SessionID {
			ambiguous = true
		}
	}
	if best != 0 {
		return found, !ambiguous
	}
	// An exact history address can belong to a standalone Codex CLI session.
	return exact, listed
}

func managedCodexCaller(row proto.Session) bool {
	return row.Agent == "codex" && row.SourceKind == proto.SourceRuntime && row.SourceInstanceID == "codex" && row.StartedByPersona
}
