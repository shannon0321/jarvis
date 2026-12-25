package hub

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

// Deletion hides a finished conversation in Persona and leaves its transcript on the node.
// The hub keeps a timestamp by machine and conversation identity.

const deletedSessionsKey = "sessions.deleted"

type deletedBook struct {
	mu     sync.Mutex
	loaded bool
	m      map[string]time.Time // "machine/session id" → when it was deleted, as saved
	// m split at the first "/": machine → session id → when. Every push looks up its machine here instead of going
	// through all the notes, which never expire. The maps are replaced, never changed, so readers keep theirs.
	byMachine map[string]map[string]time.Time
}

// notesByMachine is deletedBook.byMachine for the notes m.
func notesByMachine(m map[string]time.Time) map[string]map[string]time.Time {
	out := map[string]map[string]time.Time{}
	for k, t := range m {
		if machine, sid, ok := strings.Cut(k, "/"); ok {
			if out[machine] == nil {
				out[machine] = map[string]time.Time{}
			}
			out[machine][sid] = t
		}
	}
	return out
}

// deletedLocked reads the notes once; b.mu is held. A failed read leaves them unloaded (nothing is saved over them).
func (h *Hub) deletedLocked(ctx context.Context) bool {
	b := &h.deleted
	if b.loaded {
		return true
	}
	m := map[string]time.Time{}
	if h.store != nil {
		if _, err := h.store.Setting(ctx, deletedSessionsKey, &m); err != nil {
			h.logf("load deleted sessions: %v", err)
			return false
		}
	}
	if m == nil {
		m = map[string]time.Time{}
	}
	b.m, b.byMachine, b.loaded = m, notesByMachine(m), true
	return true
}

// deletedAt is when each deleted session of machine was deleted, by session id (nil: none). Read only: it is the
// book's own map, which nobody changes.
func (h *Hub) deletedAt(machine string) map[string]time.Time {
	b := &h.deleted
	b.mu.Lock()
	defer b.mu.Unlock()
	if !h.deletedLocked(context.Background()) {
		return nil
	}
	if !strings.Contains(machine, "/") {
		return b.byMachine[machine]
	}
	// hub.json does not forbid a "/" in a machine id; byMachine splits such notes at its first "/", so go through them.
	var out map[string]time.Time
	prefix := machine + "/"
	for k, t := range b.m {
		if sid, ok := strings.CutPrefix(k, prefix); ok {
			if out == nil {
				out = map[string]time.Time{}
			}
			out[sid] = t
		}
	}
	return out
}

func sessionHiddenByDeletion(s proto.Session, deleted map[string]time.Time) bool {
	return sessionlist.Notes(deleted).Hidden(s)
}

func (h *Hub) shown(machine string, list []proto.Session) []proto.Session {
	deleted := sessionlist.Notes(h.deletedAt(machine))
	return sessionlist.Visible(list, func(s proto.Session) bool { return s.Archived && !s.Assistant || deleted.Hidden(s) })
}

var (
	errDeleteRunning   = i18n.Err("hub-deleted_sessions.running")
	errDeleteAssistant = i18n.Err("hub-deleted_sessions.assistant")
	errDeleteUnknown   = i18n.Err("hub-deleted_sessions.unknown")
	errDeleteHeld      = i18n.Err("hub-deleted_sessions.held")
)

// deleteSession closes an idle Agent where possible, then takes it out of the apps' lists.
func (h *Hub) deleteSession(w http.ResponseWriter, r *http.Request, m *Machine) {
	id := r.PathValue("sid")
	s, found := h.decoratedSession(m, id)
	switch {
	case !found:
		if _, deleted := h.deletedAt(m.cfg.ID)[id]; deleted {
			writeJSON(w, map[string]any{"ok": true})
			return
		}
		writeErr(w, http.StatusNotFound, errDeleteUnknown)
		return
	case s.Assistant:
		writeErr(w, http.StatusBadRequest, errDeleteAssistant)
		return
	case !sessionlist.Deletable(s) || s.BackgroundWorking || s.BackgroundWaiting || len(s.Queued) > 0:
		writeErr(w, http.StatusConflict, errDeleteRunning)
		return
	case holdsMessages(s):
		// Its computer's manager would send them once the computer is back, and the first would start it again: the
		// owner deletes those first (#10661).
		writeErr(w, http.StatusConflict, errDeleteHeld)
		return
	}
	if sessionHiddenByDeletion(s, h.deletedAt(m.cfg.ID)) {
		writeJSON(w, map[string]any{"ok": true})
		return
	}
	// Do not hide a live Agent if closing it failed or it became busy. An offline
	// computer needs no RPC to remove its retained history from the lists.
	at := sessionlist.DeletionTime(time.Now().UTC(), s)
	if m.isOnline() && !s.Archived && (s.Status == proto.StatusIdle || s.Status == proto.StatusDone) {
		switch {
		case s.Capabilities != nil && s.Capabilities.Close != nil && *s.Capabilities.Close:
			if _, ok := h.callNode(w, r, m, "session.close", map[string]any{"session_id": s.SessionID, "only_idle": true}, 30*time.Second, "", nil); !ok {
				return
			}
		case s.SourceKind == "" && s.PaneID != "":
			if _, ok := h.callNode(w, r, m, "session.retire", map[string]any{"session_id": s.SessionID, "close_terminal": true}, 30*time.Second, "", nil); !ok {
				return
			}
		}
	}
	// Complete the write even if the client disconnects after the node closed it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if err := h.noteDeleted(ctx, m.cfg.ID, s.ConversationID(), at); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.managerUpdated(h.machineOwner(m.cfg.ID))
	h.sessionsChanged(m)
	writeJSON(w, map[string]any{"ok": true})
}

// holdsMessages: s's row shows messages held for it while its computer is away (proto.UndeliveredMessage.Computer).
func holdsMessages(s proto.Session) bool {
	return s.Undelivered != nil && slices.ContainsFunc(*s.Undelivered, func(u proto.UndeliveredMessage) bool { return u.Computer != "" })
}

// noteDeleted keeps deletion timestamps without expiry. A manager may retain
// an archived/restored snapshot indefinitely, including across its downtime;
// expiring a tombstone would unexpectedly revive that old conversation.
func (h *Hub) noteDeleted(ctx context.Context, machine, id string, at time.Time) error {
	if h.store == nil {
		return errors.New("no database")
	}
	b := &h.deleted
	b.mu.Lock()
	defer b.mu.Unlock()
	if !h.deletedLocked(ctx) {
		return errors.New("deleted sessions could not be read")
	}
	next := make(map[string]time.Time, len(b.m)+1)
	for k, t := range b.m {
		next[k] = t
	}
	key := machine + "/" + id
	next[key] = at
	byMachine := make(map[string]map[string]time.Time, len(b.byMachine)+1)
	maps.Copy(byMachine, b.byMachine)
	mk, sid, _ := strings.Cut(key, "/") // as notesByMachine splits it
	mine := make(map[string]time.Time, len(byMachine[mk])+1)
	maps.Copy(mine, byMachine[mk])
	mine[sid] = at
	byMachine[mk] = mine
	if err := h.store.PutSetting(ctx, deletedSessionsKey, next); err != nil {
		return err
	}
	b.m, b.byMachine = next, byMachine
	return nil
}
