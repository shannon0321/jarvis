// Package sessionplace is where a session lives in its terminal host (AGENTS/protocol/agent-states.md): the space
// (herdr: a workspace) and the slot (a tab) it runs in, named as the host's last layout names them.
package sessionplace

import (
	"cmp"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Place is a host kind with the ids of one of its spaces and of a slot in it ("" where not known).
type Place struct{ Kind, SpaceID, SlotID string }

// Asked is the space a start was asked to open in (kind "" is the default host, herdr); no place for none.
func Asked(kind, space string) Place {
	if space == "" {
		return Place{}
	}
	return Place{Kind: cmp.Or(kind, host.Herdr), SpaceID: space}
}

// ByID indexes a layout's spaces and slots by id, as Name reads them.
func ByID(spaces []host.Space, slots []host.Slot) (map[string]host.Space, map[string]host.Slot) {
	bySpace, bySlot := make(map[string]host.Space, len(spaces)), make(map[string]host.Slot, len(slots))
	for _, w := range spaces {
		bySpace[w.ID] = w
	}
	for _, t := range slots {
		bySlot[t.ID] = t
	}
	return bySpace, bySlot
}

// Name names s's space and slot as spaces and slots do. One they do not hold yet (a layout read before the host made
// it) keeps the name s has.
func Name(s *proto.Session, spaces map[string]host.Space, slots map[string]host.Slot) {
	if w, ok := spaces[s.SpaceID]; ok {
		s.SpaceName, s.SpaceIndex, s.ParentSpaceID = w.Label, int32(w.Number), w.ParentID
	}
	if t, ok := slots[s.SlotID]; ok {
		s.SlotName, s.SlotIndex = t.Label, int32(t.Number)
	}
}

// Starting lists a session that is still starting in p, the space (and tab) its host was asked for or made for it.
// Until its agent is ready the host does not list it there itself: without this the apps grouped it as in no space,
// and a new folder's or worktree's Agent sat under no project (or a space named by its bare id) until then.
func Starting(s *proto.Session, p Place) {
	if p.SpaceID == "" {
		return
	}
	s.SpaceKind, s.SpaceID, s.WorkspaceID = p.Kind, p.SpaceID, p.SpaceID
	if p.SlotID != "" {
		s.SlotID, s.TabID = p.SlotID, p.SlotID
	}
}

// Listed sets s to its row of list, placed and named as the list does (its folder's space, its host's names), and says
// whether list has it.
func Listed(s *proto.Session, list []proto.Session) bool {
	for i := range list {
		if list[i].SessionID == s.SessionID {
			*s = list[i]
			return true
		}
	}
	return false
}

// NumberedBefore: place a (its index and name) sorts before place b: a numbered place before one with no number, a
// lower number first, then the name.
func NumberedBefore(ai int32, an string, bi int32, bn string) bool {
	if (ai > 0) != (bi > 0) {
		return ai > 0
	}
	if ai != bi {
		return ai < bi
	}
	return an < bn
}

// RestFolder is the folder a session in no space ran in, "" for a session in a space, the assistant's, one in the health
// space, one listed under the session that started it, and one with no absolute folder.
func RestFolder(s *proto.Session) string {
	if s.Assistant || s.SpaceID != "" || s.Space != "" || s.ParentSessionID != "" || !(filepath.IsAbs(s.Cwd) || s.Cwd == "~" || strings.HasPrefix(s.Cwd, "~/")) {
		return ""
	}
	return s.Cwd
}
