package heldbox

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The words under a held message, in every language: a computer's name, the node's reason.
func TestHeldLinesInEveryLanguage(t *testing.T) {
	for _, l := range i18n.Langs {
		for _, r := range []heldRow{
			{Operation: Operation{State: stateWaiting}},
			{Operation: Operation{State: stateWaiting, Failure: failureUnclear}},
			{Operation: Operation{State: stateSending}},
			{Operation: Operation{State: stateFailed, Failure: failureUnclear}},
			{Operation: Operation{State: stateFailed, Failure: failureRefused, Error: "REASON"}},
			{Operation: Operation{State: stateFailed, Failure: failureRefused}},
			{Operation: Operation{State: stateFailed, Failure: failureExpired}},
		} {
			m := r.wire(l, "NAME", false)
			if m.Error == "" || strings.Contains(m.Error, "{") || strings.Contains(m.Error, "devices-held.") {
				t.Errorf("%s %+v: %q", l, r.Operation, m.Error)
			}
			if (r.State == stateWaiting || r.Failure == failureExpired) && !strings.Contains(m.Error, "NAME") {
				t.Errorf("%s %+v: %q has no computer", l, r.Operation, m.Error)
			}
			// A retried one that may have arrived says it is looked for first, not only that it waits.
			plain := (&heldRow{Operation: Operation{State: stateWaiting}}).wire(l, "NAME", false).Error
			if r.State == stateWaiting && r.Failure == failureUnclear && m.Error == plain {
				t.Errorf("%s %+v: %q is the plain waiting line", l, r.Operation, m.Error)
			}
			if r.Error != "" && !strings.Contains(m.Error, "REASON") {
				t.Errorf("%s: %q has no reason", l, m.Error)
			}
			if wantFailed := r.State == stateFailed; (m.State == proto.UndeliveredFailed) != wantFailed {
				t.Errorf("%s %+v: state %s", l, r.Operation, m.State)
			}
		}
	}
}

func TestHeldOutboxStatesAndFilters(t *testing.T) {
	h := New(Dependencies{})
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	row := func(seq int64, id, session, state, failure string) *heldRow {
		return newHeldRow(Operation{
			Seq: seq, MachineID: "mac", OpID: id, SessionID: session, State: state, Failure: failure,
			SentAt: now, HeldAt: now, Text: "fixture message body", Images: 1,
			Error: "refusal quoting fixture attachment", CredentialID: "fixture credential",
		})
	}
	checking := row(4, "checking", "checking-agent", stateWaiting, failureUnclear)
	checking.checking = true
	h.loaded = true
	h.rows = map[string][]*heldRow{"mac": {
		row(1, "unclear", "first", stateFailed, failureUnclear),
		row(2, "blocked", "first", stateWaiting, ""),
		row(3, "sending", "sending-agent", stateSending, ""),
		checking,
		row(5, "signed-out", "other-agent", stateFailed, failureSignedOut),
		row(6, "refused", "other-agent", stateFailed, failureRefused),
	}}
	query := OutboxQuery{Machine: "mac", State: "waiting", Limit: 1}
	page, next, ready := h.Outbox(query, "Computer", i18n.En)
	if !ready || len(page) != 1 || page[0].ID != "blocked" ||
		!strings.Contains(page[0].Detail, "earlier message") || next != 0 {
		t.Fatalf("unsurfaced blocker: %+v", page)
	}
	// Missing one state in the filter doesn't make a blocker vanish on a subsequent page either.
	query.State = ""
	_, query.After, _ = h.Outbox(query, "Computer", i18n.En)
	two, next, _ := h.Outbox(query, "Computer", i18n.En)
	if len(two) != 1 || two[0].Detail != page[0].Detail {
		t.Fatalf("blocker before the cursor: %+v", two)
	}
	query.After, query.Limit = next, 50
	rest, _, _ := h.Outbox(query, "Computer", i18n.En)
	if len(rest) != 4 {
		t.Fatalf("remaining states %+v", rest)
	}
	if rest[0].State != "sending" || rest[0].CanRetry || rest[0].CanDiscard {
		t.Errorf("sending row %+v", rest[0])
	}
	if rest[1].State != "checking" || rest[1].CanRetry || !rest[1].CanDiscard {
		t.Errorf("checking row %+v", rest[1])
	}
	if rest[2].CanRetry || !rest[2].CanDiscard || rest[2].Failure != "signed_out" ||
		!rest[3].CanRetry || !rest[3].CanDiscard || rest[3].Failure != "refused" {
		t.Errorf("failed rows %+v", rest[2:])
	}
	query.After, query.Session, query.State = 0, "other-agent", "failed"
	failed, _, _ := h.Outbox(query, "Computer", i18n.En)
	if len(failed) != 2 || failed[0].ID != "signed-out" || failed[1].ID != "refused" {
		t.Fatalf("combined filters %+v", failed)
	}
	if strings.Contains(rest[3].Detail, "fixture attachment") {
		t.Fatalf("refusal leaked message data: %q", rest[3].Detail)
	}
}
