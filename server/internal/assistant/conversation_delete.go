package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

const deletedConversationsKey = managerstore.ConversationDeletionsKey

type durableConversationDeletions interface {
	PutConversationDeletion(context.Context, string, string, json.RawMessage) error
	ConversationDeletion(context.Context, string, string) (json.RawMessage, bool, error)
	ConversationDeletedID(context.Context, string) (bool, error)
}

type deletedConversation = sessionlist.Conversation

type conversationDeleteBook struct {
	mu     sync.Mutex
	loaded bool
	rows   map[string]deletedConversation
}

func (s *Service) loadDeletedConversations(ctx context.Context) error {
	b := &s.deletedConversations
	_, durable := s.store().(durableConversationDeletions)
	if b.loaded && !durable {
		return nil
	}
	rows := map[string]deletedConversation{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, deletedConversationsKey, &rows); err != nil {
			return err
		}
	}
	if rows == nil {
		rows = map[string]deletedConversation{}
	}
	b.rows, b.loaded = rows, true
	return nil
}

func (s *Service) deletedConversation(ctx context.Context, machine, id string) (deletedConversation, bool, error) {
	if st, ok := s.store().(durableConversationDeletions); ok {
		for _, alias := range s.physicalAliases(machine) {
			raw, found, err := st.ConversationDeletion(ctx, alias, id)
			if err != nil {
				return deletedConversation{}, false, err
			}
			if !found {
				continue
			}
			var row deletedConversation
			if err := json.Unmarshal(raw, &row); err != nil {
				return row, false, err
			}
			return row, true, nil
		}
		return deletedConversation{}, false, nil
	}
	b := &s.deletedConversations
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := s.loadDeletedConversations(ctx); err != nil {
		return deletedConversation{}, false, err
	}
	if len(b.rows) == 0 {
		return deletedConversation{}, false, nil
	}
	for _, alias := range s.physicalAliases(machine) {
		if row, ok := b.rows[runtimeListID(alias, id)]; ok {
			return row, true, nil
		}
	}
	return deletedConversation{}, false, nil
}

func (s *Service) sessionNotes(ctx context.Context, machine string) sessionlist.Notes {
	return s.hello(ctx).SessionDeletions[s.canonical(machine)]
}

// hiddenSessions uses immutable snapshots of Hub tombstones and explicit restores.
func (s *Service) hiddenSessions(ctx context.Context, machine string) func(proto.Session) bool {
	notes, records := s.sessionNotes(ctx, machine), s.agentArchives.snapshot(s.canonical(machine))
	return func(row proto.Session) bool {
		if !notes.Hidden(row) {
			return false
		}
		if row.IsDeleted() || records == nil {
			return true
		}
		rec, ok := rowArchive(s.canonical(machine), row, *records, nil)
		if !ok || !rec.ExplicitRestore {
			return true
		}
		row.ArchiveChangedAt = &rec.ChangedAt
		row.SetExplicitArchiveRestore(true)
		return notes.Hidden(row)
	}
}

func (s *Service) sessionDeleted(ctx context.Context, machine, id string) bool {
	row, ok := s.rawNodeSession(machine, id)
	if !ok {
		row.SessionID = id
	}
	return id != "" && s.hiddenSessions(ctx, machine)(row)
}

func (s *Service) conversationAvailable(ctx context.Context, machine, id string) error {
	if id == "" {
		return nil
	}
	_, deleted, err := s.deletedConversation(ctx, machine, id)
	if err != nil {
		return err
	}
	if deleted || s.sessionDeleted(ctx, machine, id) {
		return &rpc.Error{Code: "conversation_deleted", Message: i18n.T(s.lang(ctx), "assistant-conversation_delete.deleted")}
	}
	return nil
}

// deletedRow is also sent through fleet.sessions so the hub can enforce the
// manager's decision on old links and subscriptions, even while it reconnects.
func (s *Service) deletedRow(ctx context.Context, row deletedConversation) proto.Session {
	session := proto.Session{MachineID: row.Machine, SessionID: row.ID, Assistant: true,
		Space: row.Space, Title: i18n.T(s.lang(ctx), "assistant-conversation_delete.deleted"), Status: proto.StatusOffline}
	session.SetDeleted(true)
	return session
}

func (s *Service) deletionRows(ctx context.Context, machine string, list []proto.Session, complete bool) []proto.Session {
	hidden := s.hiddenSessions(ctx, machine)
	list = sessionlist.Visible(list, func(row proto.Session) bool { return hidden(row) && (!complete || !row.IsDeleted()) })
	b := &s.deletedConversations
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := s.loadDeletedConversations(ctx); err != nil {
		// Do not expose assistant history while its deletion ledger is unreadable.
		kept := list[:0]
		for _, row := range list {
			if !row.Assistant {
				kept = append(kept, row)
			}
		}
		return kept
	}
	aliases := s.physicalAliases(machine)
	lookup := func(id string) (deletedConversation, bool) {
		for _, alias := range aliases {
			if row, ok := b.rows[runtimeListID(alias, id)]; ok {
				return row, true
			}
		}
		return deletedConversation{}, false
	}
	return sessionlist.ProjectConversations(list, b.rows, machine, complete, lookup, s.physicalSameMachine,
		func(row deletedConversation) proto.Session { return s.deletedRow(ctx, row) })
}

func conversationContentEvent(kind string) bool {
	switch kind {
	case "assistant_feed", "assistant_view", "assistant_view_action", "assistant_view_block":
		return true
	}
	return false
}

func (s *Service) conversationIDAvailable(ctx context.Context, id string) error {
	b := &s.deletedConversations
	b.mu.Lock()
	defer b.mu.Unlock()
	return s.conversationIDAvailableLocked(ctx, id)
}

func (s *Service) conversationIDAvailableLocked(ctx context.Context, id string) error {
	if st, ok := s.store().(durableConversationDeletions); ok {
		deleted, err := st.ConversationDeletedID(ctx, id)
		if err != nil {
			return err
		}
		if deleted {
			return &rpc.Error{Code: "conversation_deleted", Message: i18n.T(s.lang(ctx), "assistant-conversation_delete.deleted")}
		}
		return nil
	}
	if err := s.loadDeletedConversations(ctx); err != nil {
		return err
	}
	for _, row := range s.deletedConversations.rows {
		if row.ID == id {
			return &rpc.Error{Code: "conversation_deleted", Message: i18n.T(s.lang(ctx), "assistant-conversation_delete.deleted")}
		}
	}
	return nil
}

// A feed can finish its database reads after deletion. Serialize its final
// check and response write with the tombstone commit, not just the route entry.
func (s *Service) writeConversationJSON(ctx context.Context, w http.ResponseWriter, id string, value any) {
	s.deletedConversations.mu.Lock()
	defer s.deletedConversations.mu.Unlock()
	if err := s.conversationIDAvailableLocked(ctx, id); err != nil {
		apierr.Call(w, err)
		return
	}
	apierr.WriteJSON(w, value)
}

func conversationWrite(method string) bool {
	switch method {
	case "assistant.send", "session.send", DeviceSessionSendOnce, "session.start", "session.resume", "session.fork", "session.rewind", assistantwire.DeviceAssistantAnswerAgain:
		return true
	}
	return false
}

// Check every referenced identity: a resume may name both a new session id and
// the old transcript it would copy, and neither may bypass a tombstone.
func (s *Service) conversationParamsAvailable(ctx context.Context, machine string, params any) error {
	for _, id := range sessionlist.References(params) {
		if id == "" {
			continue
		}
		if err := s.conversationAvailable(ctx, machine, id); err != nil {
			return err
		}
	}
	return nil
}
