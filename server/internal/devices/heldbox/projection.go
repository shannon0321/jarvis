package heldbox

import (
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Message projects the response for a held message.
func (h *Book) Message(machine, session, id string, lang i18n.Lang, computer func() string) proto.UndeliveredMessage {
	var row heldRow
	found, behind := false, false
	h.mu.Lock()
	for _, r := range h.rows[machine] {
		if r.SessionID != session {
			continue
		}
		if r.OpID == id {
			row, found = *r, true
			break
		}
		behind = behind || r.awaitsOwner()
	}
	h.mu.Unlock()
	name := computer()
	msg := proto.UndeliveredMessage{ID: id, State: proto.UndeliveredWaiting, Computer: name, // gone meanwhile (sent, deleted)
		Error: i18n.T(lang, "devices-held.waiting", i18n.Args{"name": name})}
	if found {
		msg = row.wire(lang, name, behind)
	}
	return msg
}

// Messages projects the in-memory queue by session, oldest first.
func (h *Book) Messages(machine string, lang i18n.Lang, computer func() string) map[string][]proto.UndeliveredMessage {
	h.mu.Lock()
	rows := h.rows[machine]
	if len(rows) == 0 {
		h.mu.Unlock()
		return nil
	}
	snap := make([]heldRow, len(rows))
	for i, r := range rows {
		snap[i] = *r
	}
	h.mu.Unlock()
	name := computer()
	out := map[string][]proto.UndeliveredMessage{}
	behind := map[string]bool{} // a message of the session before it may have arrived
	for i := range snap {
		r := &snap[i]
		out[r.SessionID] = append(out[r.SessionID], r.wire(lang, name, behind[r.SessionID]))
		if r.awaitsOwner() {
			behind[r.SessionID] = true
		}
	}
	return out
}

// wire is r as its row shows it: the owner's message with the line under it.
func (r *heldRow) wire(lang i18n.Lang, computer string, behind bool) proto.UndeliveredMessage {
	m := proto.UndeliveredMessage{ID: r.OpID, Text: r.Text, Images: r.Images, At: r.SentAt, State: proto.UndeliveredWaiting,
		Computer: computer, HeldForInteraction: r.OwnerInteraction}
	switch {
	case r.State == stateFailed:
		// Every way it stopped is failed on the wire: an older app takes any other state for one sent by itself.
		m.State = proto.UndeliveredFailed
		switch r.Failure {
		case failureRefused:
			reason := r.Error
			if reason == "" {
				reason = i18n.T(lang, "devices-held.no_reason")
			}
			m.Error = i18n.T(lang, "devices-held.refused", i18n.Args{"reason": reason})
		case failureExpired:
			m.Error = i18n.T(lang, "devices-held.expired", i18n.Args{"name": computer})
		case failureUnconfirmed:
			m.Error = i18n.T(lang, "devices-held.unconfirmed")
		case failureSignedOut:
			m.Error = i18n.T(lang, "undelivered.signed_out")
			m.DeleteOnly = true
		default:
			m.Error = i18n.T(lang, "devices-held.unclear")
		}
	case r.State == stateSending:
		m.Error = i18n.T(lang, "devices-held.sending")
	case behind:
		m.Error = i18n.T(lang, "devices-held.behind")
	case r.checkFirst():
		m.Error = i18n.T(lang, "devices-held.check", i18n.Args{"name": computer})
	case r.OwnerInteraction:
		m.Error = i18n.T(lang, "devices-held.owner_wait")
	case r.Interaction:
		m.Error = i18n.T(lang, "devices-held.interaction_wait")
	default:
		m.Error = i18n.T(lang, "devices-held.waiting", i18n.Args{"name": computer})
	}
	return m
}

type OutboxQuery struct {
	Machine string
	Session string
	State   string
	After   int64
	Limit   int
}

type outboxRow struct {
	row     heldRow
	behind  bool
	revoked bool
}

// Outbox projects a page from memory and returns a sequence for the next page.
func (h *Book) Outbox(q OutboxQuery, computer string, lang i18n.Lang) ([]devicewire.HeldOutboxMessage, int64, bool) {
	rows, next, ready := h.outboxRows(q)
	if !ready {
		return nil, 0, false
	}
	messages := make([]devicewire.HeldOutboxMessage, 0, len(rows))
	for _, r := range rows {
		messages = append(messages, r.message(lang, computer))
	}
	return messages, next, true
}

func (h *Book) outboxRows(q OutboxQuery) ([]outboxRow, int64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.loaded {
		return nil, 0, false
	}
	rows := h.rows[q.Machine]
	out := make([]outboxRow, 0, min(len(rows), q.Limit))
	blocked := make(map[string]bool)
	var last int64
	for _, r := range rows {
		if q.Session != "" && r.SessionID != q.Session {
			continue
		}
		behind := blocked[r.SessionID]
		if r.awaitsOwner() {
			blocked[r.SessionID] = true
		}
		if r.Seq <= q.After || q.State != "" && q.State != heldOutboxState(r) {
			continue
		}
		if len(out) == q.Limit {
			return out, last, true
		}
		out = append(out, outboxRow{row: *r, behind: behind, revoked: h.revoked[r.CredentialID]})
		last = r.Seq
	}
	return out, 0, true
}

func heldOutboxState(r *heldRow) string {
	if r.checking {
		return devicewire.HeldOutboxChecking
	}
	switch r.State {
	case stateSending:
		return devicewire.HeldOutboxSending
	case stateFailed:
		return devicewire.HeldOutboxFailed
	default:
		return devicewire.HeldOutboxWaiting
	}
}

func (r outboxRow) message(lang i18n.Lang, computer string) devicewire.HeldOutboxMessage {
	row := r.row
	state := heldOutboxState(&row)
	var detail string
	switch {
	case row.Failure == failureRefused && state == devicewire.HeldOutboxFailed:
		// An Agent's raw refusal can quote message data. The inventory only shows its category.
		detail = i18n.T(lang, "outbox.refused")
	case state == devicewire.HeldOutboxChecking:
		detail = i18n.T(lang, "outbox.checking")
	case r.behind && state == devicewire.HeldOutboxWaiting:
		detail = i18n.T(lang, "outbox.behind")
	default:
		detail = row.wire(lang, computer, false).Error
	}
	canDiscard := state != devicewire.HeldOutboxSending && !row.busy
	return devicewire.HeldOutboxMessage{
		ID: row.OpID, SessionID: row.SessionID, SentAt: row.SentAt, HeldAt: row.HeldAt,
		State: state, Failure: row.Failure, Detail: detail,
		CanRetry:   state == devicewire.HeldOutboxFailed && canDiscard && !r.revoked && row.Failure != failureSignedOut,
		CanDiscard: canDiscard,
	}
}
