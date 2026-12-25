package sessionlist

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Notes maps retained session identities to their deletion time.
type Notes map[string]time.Time

// ByMachine is the deletion ledger projected to a manager's owned machines.
type ByMachine map[string]map[string]time.Time

// Merge returns an immutable snapshot, keeping the newest deletion on overlapping updates.
func (old ByMachine) Merge(incoming ByMachine) ByMachine {
	if len(old) == 0 {
		return incoming
	}
	merged := maps.Clone(old)
	for machine, notes := range incoming {
		current := maps.Clone(old[machine])
		if current == nil {
			current = Notes{}
		}
		for id, at := range notes {
			if at.After(current[id]) {
				current[id] = at
			}
		}
		merged[machine] = current
	}
	return merged
}

// DeletionTime returns the tombstone timestamp for deleting s at now so minor
// clock skew on a node cannot leave s.UpdatedAt ahead of its own deletion.
func DeletionTime(now time.Time, s proto.Session) time.Time {
	if s.UpdatedAt.After(now) {
		return s.UpdatedAt
	}
	return now
}

func activeTurn(s proto.Session) bool {
	return s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked || s.Starting || s.PendingInteractions > 0
}

func hasActivityAfter(s proto.Session, at time.Time) bool {
	return s.UpdatedAt.After(at) || activeTurn(s)
}

// externalClaudeSession reports whether s belongs to Claude Desktop or an
// external Claude CLI session whose transcript can resume outside Persona
// after a Persona deletion hid it.
func externalClaudeSession(s proto.Session) bool {
	switch s.SourceKind {
	case proto.SourceClaudeDesktop, proto.SourceClaudeTerminal:
		return true
	case "":
		return s.Agent == "claude" && s.PaneID == "" && !s.StartedByPersona
	default:
		return false
	}
}

// DeletedAt returns the effective Hub deletion time for s, or zero when no
// tombstone in n still hides s. Direct tombstones stay durable except when an
// external Claude Desktop or CLI session resumes with newer activity; alias
// tombstones stay durable for Antigravity (equivalent ids of the same cascade),
// while historical prior or forked aliases on other agents do not hide a newer
// session that has activity after the alias was deleted.
func (n Notes) DeletedAt(s proto.Session) time.Time {
	var at time.Time
	if own := n[s.SessionID]; !own.IsZero() && (!externalClaudeSession(s) || !hasActivityAfter(s, own)) {
		at = own
	}
	for _, alias := range s.Aliases() {
		other := n[alias]
		if other.IsZero() || !other.After(at) {
			continue
		}
		if s.Agent != "agy" && hasActivityAfter(s, other) {
			continue
		}
		at = other
	}
	return at
}

// Hidden applies both node deletion and effective Hub tombstones. A newer
// explicit owner restore supersedes an otherwise durable tombstone.
func (n Notes) Hidden(s proto.Session) bool {
	if s.IsDeleted() {
		return true
	}
	at := n.DeletedAt(s)
	return !at.IsZero() && (!s.ExplicitArchiveRestore() || s.ArchiveChangedAt == nil || !s.ArchiveChangedAt.After(at))
}

// Visible shares the original inventory when no row is hidden.
func Visible(rows []proto.Session, hidden func(proto.Session) bool) []proto.Session {
	for first, row := range rows {
		if hidden(row) {
			kept := make([]proto.Session, first, len(rows)-1)
			copy(kept, rows[:first])
			for _, next := range rows[first+1:] {
				if !hidden(next) {
					kept = append(kept, next)
				}
			}
			return kept
		}
	}
	return rows
}

// References returns session addresses in node requests.
func References(params any) [3]string {
	var ids [3]string
	if p, ok := params.(map[string]any); ok {
		ids[0], _ = p["session_id"].(string)
		ids[1], _ = p["resume_session_id"].(string)
		ids[2], _ = p["new_session_id"].(string)
	} else {
		b, _ := json.Marshal(params)
		var p struct {
			SessionID string `json:"session_id"`
			Resume    string `json:"resume_session_id"`
			New       string `json:"new_session_id"`
		}
		_ = json.Unmarshal(b, &p)
		ids = [3]string{p.SessionID, p.Resume, p.New}
	}
	return ids
}

// RecentDirectories keeps node-verified directories that visible Agents used.
func RecentDirectories(rows []proto.Session, recents []proto.RecentDir) []proto.RecentDir {
	paths := make(map[string]bool, len(rows))
	for _, row := range rows {
		if !row.Assistant && !row.HiddenByDirectory() {
			if row.Cwd != "" {
				paths[dirKey(row.Cwd)] = true
			}
			if row.WorkspaceCwd != "" {
				paths[dirKey(row.WorkspaceCwd)] = true
			}
		}
	}
	return slices.DeleteFunc(recents, func(d proto.RecentDir) bool {
		return !paths[dirKey(d.Path)]
	})
}

func dirKey(path string) string {
	if len(path) <= 1 {
		return path
	}
	return strings.TrimRight(path, "/\\")
}

// Deletable checks whether a row is stopped and has no pending interaction.
func Deletable(s proto.Session) bool {
	switch s.Status {
	case proto.StatusOffline, proto.StatusDone, proto.StatusIdle, proto.StatusUnknown, proto.StatusInterrupted:
		return !s.Starting && !s.Assistant && s.PendingInteractions == 0
	}
	return false
}
