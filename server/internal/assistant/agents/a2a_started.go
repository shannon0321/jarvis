package agents

import (
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type startedAgent struct {
	Ref
	At      time.Time
	Pending bool
}

// started lists launches attributed to task, or launches by ref when there is no parent task.
func (s *Domain) started(ctx context.Context, ref Ref, task string, since time.Time) ([]startedAgent, error) {
	st, err := s.store()
	if err != nil {
		return nil, nil
	}
	owner := SessionCaller(ref).Owner
	var rows []managerstore.A2ARow
	if task != "" {
		rows, err = st.A2ATaskStarts(ctx, owner, task, since)
	} else {
		rows, err = st.A2AStarts(ctx, owner, since)
	}
	if err != nil {
		return nil, err
	}
	var out []startedAgent
	for _, row := range rows {
		m, err := decodeMessage(&row, nil)
		if err != nil {
			return nil, err
		}
		if m.State != a2aFailed && m.TargetSession != "" && (task != "" || m.Start.ParentTask == "") {
			out = append(out, startedAgent{Ref: m.target(), At: m.Created, Pending: m.Start.Pending})
		}
	}
	return out, nil
}

// TaskSpawnOrigins loads authenticated A2A correspondence for available, unassigned sessions before task writes.
func (s *Domain) TaskSpawnOrigins(ctx context.Context, machine string, list []proto.Session,
	worker func(Ref, time.Time) (todo string, assigned bool)) []managerstore.A2ALaunchOrigin {
	var targets []string
	for _, session := range list {
		if _, assigned := worker(Ref{machine, session.SessionID}, time.Time{}); !assigned && session.SpawnFrom == "" &&
			session.Status != proto.StatusOffline && !session.Archived && !session.IsDeleted() {
			targets = append(targets, session.SessionID)
		}
	}
	st, err := s.store()
	if err != nil || len(targets) == 0 {
		return nil
	}
	rows, err := st.A2ALaunchOrigins(ctx, machine, targets)
	if err != nil {
		s.logf("A2A launch lineage: %v", err)
	}
	return rows
}

// StartedName is what the Agent that started ref called it (peerName), and whether it gave it that title; "" for a session no
// Agent started.
func (s *Domain) StartedName(ctx context.Context, ref Ref) (name string, given bool) {
	st, err := s.store()
	if err != nil {
		return "", false
	}
	spawn, err := st.A2ASpawn(ctx, ref.Machine, ref.Session)
	if err != nil {
		s.logf("A2A launch name: %v", err)
	}
	return peerName(spawn.Label, spawn.Words), spawn.Label != ""
}

// peerName is the title a peer's creator gave it, else the first clause of what it was given to do.
func peerName(label, words string) string {
	if label = textfmt.OneLine(transcript.Title(label)); label == "" {
		label = textfmt.Clause(transcript.Title(words), maxPeerTitle)
	}
	return textfmt.Clip(label, maxPeerTitle)
}

// AnnotateTaskSpawns attaches the existing spawn marker after task membership is fenced by the caller.
func AnnotateTaskSpawns(machine string, list []proto.Session, rows []managerstore.A2ALaunchOrigin,
	worker func(Ref, time.Time) (string, bool)) []proto.Session {
	if len(rows) == 0 {
		return list
	}
	origins := make(map[Ref]managerstore.A2ALaunchOrigin, len(rows))
	for _, row := range rows {
		origins[Ref{row.Machine, row.Session}] = row
	}
	list = slices.Clone(list)
	for i := range list {
		session := &list[i]
		if session.SpawnFrom != "" {
			continue
		}
		origin, ok := origins[Ref{machine, session.SessionID}]
		if !ok {
			continue
		}
		immediate := Ref{origin.ParentMachine, origin.ParentSession}
		seen := map[Ref]bool{{machine, session.SessionID}: true}
		for current := origin; ; {
			parent := Ref{current.ParentMachine, current.ParentSession}
			if seen[parent] {
				break
			}
			seen[parent] = true
			if todo, assigned := worker(parent, current.Created); assigned {
				if todo != "" {
					session.SpawnFrom = todo + "@" + immediate.Machine + "/" + immediate.Session
					if name := peerName(origin.Label, origin.Words); name != "" {
						session.Title = name
					}
				}
				break
			}
			next, ok := origins[parent]
			if !ok || next.Created.After(current.Created) {
				break
			}
			current = next
		}
	}
	return list
}
