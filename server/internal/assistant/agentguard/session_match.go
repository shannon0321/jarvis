package agentguard

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// SessionMatch is a session and its computer, already filtered to the caller's scope.
type SessionMatch struct {
	Machine assistantwire.Device
	Session proto.Session
	Alias   bool // the requested full ID is a published transcript alias
}

// SessionVisible excludes deleted, hidden and archived Assistant conversations from agent tools.
func SessionVisible(c proto.Session) bool {
	return !c.HiddenByDirectory() && !c.IsDeleted() && !(c.Assistant && c.Archived)
}

// MatchMachine finds a device by exact ID, else by name or SSH alias (case-insensitive).
func MatchMachine(devices []assistantwire.Device, id string) (assistantwire.Device, bool) {
	for _, m := range devices {
		if m.ID == id {
			return m, true
		}
	}
	for _, m := range devices {
		if strings.EqualFold(m.Name, id) || strings.EqualFold(m.SSHHost, id) {
			return m, true
		}
	}
	return assistantwire.Device{}, false
}

// MachineIDs formats device IDs as a comma-separated list.
func MachineIDs(devices []assistantwire.Device) string {
	ids := make([]string, 0, len(devices))
	for _, m := range devices {
		ids = append(ids, m.ID)
	}
	return strings.Join(ids, ", ")
}

// ResolveSession selects an exact ID first, then live prefixes, then historical prefixes.
// It keeps exact historical IDs usable and asks the caller to disambiguate any tie.
func ResolveSession(id string, candidates []SessionMatch) (SessionMatch, error) {
	var matches []SessionMatch
	best := 0
	for _, c := range candidates {
		rank := 1
		switch {
		case c.Session.SessionID == id:
			rank = 4
		case c.Alias:
			rank = 3
		case len(id) < 6 || !strings.HasPrefix(c.Session.SessionID, id):
			continue
		case !c.Session.Archived && !EndedSession(c.Session):
			rank = 2
		}
		if rank > best {
			best, matches = rank, matches[:0]
		}
		if rank == best {
			matches = append(matches, c)
		}
	}
	switch len(matches) {
	case 0:
		return SessionMatch{}, fmt.Errorf("no agent %s (use agents_list)", id)
	case 1:
		return matches[0], nil
	}
	slices.SortFunc(matches, func(a, b SessionMatch) int {
		return cmp.Or(cmp.Compare(a.Session.SessionID, b.Session.SessionID), cmp.Compare(a.Machine.ID, b.Machine.ID))
	})
	const maxShown = 10
	var msg strings.Builder
	fmt.Fprintf(&msg, "session_id %s is ambiguous; use the full session id (and machine if available). Candidates:", id)
	for _, match := range matches[:min(len(matches), maxShown)] {
		c := match.Session
		state := cmp.Or(ListStateLabel(c), c.Status, "unknown")
		if c.Archived {
			state = "archived"
		}
		fmt.Fprintf(&msg, "\n- session_id=%s · %q · %s · machine=%s", c.SessionID, textfmt.ListLabel(c), state, match.Machine.ID)
	}
	if len(matches) > maxShown {
		fmt.Fprintf(&msg, "\n(%d more; narrow with agents_list)", len(matches)-maxShown)
	}
	return SessionMatch{}, fmt.Errorf("%s", msg.String())
}

// QualifiedSession splits a session reference as todo_get and the handover snapshot print it, "<machine>/<session_id>";
// ok is false for a bare session id.
func QualifiedSession(ref string) (machine, session string, ok bool) {
	machine, session, ok = strings.Cut(strings.TrimSpace(ref), "/")
	machine, session = strings.TrimSpace(machine), strings.TrimSpace(session)
	return machine, session, ok && machine != "" && session != "" && !strings.Contains(session, "/")
}

// CheckSessionArg refuses a session_id argument that cannot name a session, such as a to-do's id, before anything is
// looked up: "machine/session", as todo_get prints it, or a session id (or its leading part).
func CheckSessionArg(ref string) error {
	if _, session, ok := QualifiedSession(ref); ok {
		ref = session
	}
	if _, err := proto.ParseSessionID(ref); err != nil {
		return proto.RefuseWork(proto.WorkErrorInvalidArguments, err)
	}
	return nil
}
