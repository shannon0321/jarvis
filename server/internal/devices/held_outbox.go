package devices

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devices/heldbox"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type heldOutboxQuery struct {
	machine string
	session string
	state   string
	after   int64
	limit   int
}

func outboxQuery(r *http.Request, machine string) (heldOutboxQuery, bool) {
	q := r.URL.Query()
	out := heldOutboxQuery{machine: machine, session: q.Get("session"), state: q.Get("state"), limit: devicewire.HeldOutboxPageSize}
	if !devicewire.HeldOutboxStateValid(out.state) {
		return out, false
	}
	if size := q.Get("limit"); size != "" {
		n, err := strconv.Atoi(size)
		if err != nil || n < 1 || n > devicewire.HeldOutboxMaxPage {
			return out, false
		}
		out.limit = n
	}
	if raw := q.Get("after"); raw != "" {
		buf, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil || len(buf) != 16 {
			return out, false
		}
		out.after = int64(binary.BigEndian.Uint64(buf))
		if out.after <= 0 || raw != out.cursor(out.after) {
			return out, false
		}
	}
	return out, true
}

// A page cursor follows the database insertion sequence, even if a prior row disappears or is retried. Binding the
// cursor to its filters prevents accidentally resuming a different search. It carries no authorization.
func (q heldOutboxQuery) cursor(seq int64) string {
	scope := sha256.Sum256([]byte(strings.Join([]string{q.machine, q.session, q.state}, "\x00")))
	var buf [16]byte
	binary.BigEndian.PutUint64(buf[:], uint64(seq))
	copy(buf[8:], scope[:8])
	return base64.RawURLEncoding.EncodeToString(buf[:])
}

func (d *Devices) listHeldOutbox(w http.ResponseWriter, r *http.Request, m *Machine) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get(assistantwire.RoleHeader) != "full" || r.Header.Get(assistantwire.PersonHeader) != "1" {
		writeErrCode(w, http.StatusForbidden, proto.CodeReadOnly, i18n.Err("outbox.read_only"))
		return
	}
	q, ok := outboxQuery(r, m.cfg.ID)
	if !ok {
		writeErr(w, http.StatusBadRequest, i18n.Err("outbox.invalid_page"))
		return
	}
	computer := m.name()
	messages, next, ready := d.heldQueue().Outbox(heldbox.OutboxQuery{
		Machine: q.machine, Session: q.session, State: q.state, After: q.after, Limit: q.limit,
	}, computer, i18n.From(r.Context()))
	if !ready {
		// Loading the queue also reconciles interrupted sends. The read must leave that to the delivery loop.
		writeErrCode(w, http.StatusServiceUnavailable, "outbox_unavailable", i18n.Err("outbox.unavailable"))
		return
	}
	page := devicewire.HeldOutboxPage{MachineID: q.machine, Computer: computer, Messages: messages}
	if next > 0 {
		page.NextCursor = q.cursor(next)
	}
	writeJSON(w, page)
}

// postHeldRetry: POST /api/v1/sessions/{mid}/{sid}/held/{msg}/retry → {"ok":true}.
func (d *Devices) postHeldRetry(w http.ResponseWriter, r *http.Request, m *Machine) {
	d.heldRoute(w, r, m, d.heldRetry)
}

// deleteHeld: DELETE /api/v1/sessions/{mid}/{sid}/held/{msg} → {"ok":true}.
func (d *Devices) deleteHeld(w http.ResponseWriter, r *http.Request, m *Machine) {
	d.heldRoute(w, r, m, d.heldDelete)
}

// heldRoute serves the owner's change of a held message from a person's full device: 404 when there is no such message,
// 409 while it is being sent.
func (d *Devices) heldRoute(w http.ResponseWriter, r *http.Request, m *Machine,
	act func(ctx context.Context, machine, sid, msg string) (bool, error)) {
	// A Retry sends it again with its sender's provenance: only a person's own full device may (not the hub's token, not
	// a pairing code), as the hub says.
	if r.Header.Get(assistantwire.RoleHeader) != "full" || r.Header.Get(assistantwire.PersonHeader) != "1" {
		writeErrCode(w, http.StatusForbidden, proto.CodeReadOnly, i18n.Err("devices-held.read_only"))
		return
	}
	found, err := act(r.Context(), m.cfg.ID, r.PathValue("sid"), r.PathValue("msg"))
	switch {
	case errors.Is(err, errHeldSendingNow), errors.Is(err, errHeldSignedOut):
		writeErrCode(w, http.StatusConflict, "conflict", err)
	case err != nil: // the store did not answer: the same 503 and code the manager's logical route answers
		writeErrCode(w, http.StatusServiceUnavailable, proto.CodeHeldUnavailable, err)
	case !found:
		writeErr(w, http.StatusNotFound, i18n.Err("devices-held.not_found"))
	default:
		writeJSON(w, map[string]any{"ok": true})
	}
}

// heldStore keeps the held messages (db.DB); a store without it holds none: a send fails as before.
type heldStore interface {
	HoldOperation(ctx context.Context, op managerstore.HeldOperation) (managerstore.HeldOperation, bool, error)
	HeldOperationOf(ctx context.Context, kind, machine, session, opID string) (managerstore.HeldOperation, bool, error)
	HeldOperations(ctx context.Context, kind string) ([]managerstore.HeldOperation, error)
	RecoverHeldOperations(ctx context.Context, kind string) (int64, error)
	ClaimHeldOperation(ctx context.Context, seq int64, at time.Time) (managerstore.HeldOperation, bool, error)
	SettleHeldOperation(ctx context.Context, seq int64, from, state, failure, reason string) (bool, error)
	SettleHeldTry(ctx context.Context, seq int64, attempts int, state, failure, reason string) (bool, error)
	DeleteHeldTry(ctx context.Context, seq int64, attempts int) (bool, error)
	ConfirmHeldOperation(ctx context.Context, seq int64) (bool, error)
	DiscardHeldTry(ctx context.Context, seq int64, attempts int) (bool, error)
	RetryHeldOperation(ctx context.Context, seq int64, at time.Time) (ok, check bool, err error)
	RenewHeldOperation(ctx context.Context, seq int64, at time.Time) (bool, error)
	DeleteHeldOperation(ctx context.Context, seq int64, states ...string) (bool, error)
	DeleteUnsureHeld(ctx context.Context, kind, machine, session, opID string) (bool, error)
}

type heldStorage struct{ heldStore }

func heldOperation(op managerstore.HeldOperation) heldbox.Operation {
	return heldbox.Operation{
		Seq: op.Seq, OpID: op.OpID, MachineID: op.MachineID, SessionID: op.SessionID, Call: op.Call,
		Lang: op.Lang, State: op.State, Failure: op.Failure, Error: op.Error, SentAt: op.SentAt, HeldAt: op.HeldAt,
		TriedAt: op.TriedAt, Attempts: op.Attempts, Text: op.Text, Images: op.Images, CredentialID: op.CredentialID,
		Interaction: op.Interaction, OwnerInteraction: op.OwnerInteraction,
	}
}

func (s heldStorage) Put(ctx context.Context, op heldbox.Operation) (heldbox.Operation, bool, error) {
	saved, fresh, err := s.HoldOperation(ctx, managerstore.HeldOperation{
		Kind: managerstore.HeldKindMessage, OpID: op.OpID, MachineID: op.MachineID, SessionID: op.SessionID,
		Call: op.Call, Lang: op.Lang, SentAt: op.SentAt, HeldAt: op.HeldAt,
	})
	return heldOperation(saved), fresh, err
}

func (s heldStorage) Lookup(ctx context.Context, machine, session, id string) (heldbox.Operation, bool, error) {
	op, found, err := s.HeldOperationOf(ctx, managerstore.HeldKindMessage, machine, session, id)
	return heldOperation(op), found, err
}

func (s heldStorage) List(ctx context.Context) ([]heldbox.Operation, error) {
	ops, err := s.HeldOperations(ctx, managerstore.HeldKindMessage)
	if err != nil {
		return nil, err
	}
	rows := make([]heldbox.Operation, len(ops))
	for i, op := range ops {
		rows[i] = heldOperation(op)
	}
	return rows, nil
}

func (s heldStorage) Recover(ctx context.Context) (int64, error) {
	return s.RecoverHeldOperations(ctx, managerstore.HeldKindMessage)
}

func (s heldStorage) Claim(ctx context.Context, seq int64, at time.Time) (heldbox.Operation, bool, error) {
	op, claimed, err := s.ClaimHeldOperation(ctx, seq, at)
	return heldOperation(op), claimed, err
}

func (s heldStorage) DeleteUnsure(ctx context.Context, machine, session, id string) (bool, error) {
	return s.DeleteUnsureHeld(ctx, managerstore.HeldKindMessage, machine, session, id)
}

func (d *Devices) heldStore() heldStore {
	s, _ := d.opts.Store.(heldStore)
	return s
}
