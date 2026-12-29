package decisions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The words a shared chat's conversation held for the owner (assistant/rooms/roomagent): one card of the owner's queue
// per held line. Sending it releases that line and no other, keeping it drops the line, and neither wakes a model: the
// pick is committed with its delivery, which Deliver repeats until the chat has taken it. The card's state hash covers
// the words and who reads them, so a press on a card that reads differently now is refused and the card shown anew.

// releaseKeyPrefix namespaces those cards.
const releaseKeyPrefix = "room/"

// The card's two actions.
const releaseSend, releaseKeep = "send", "keep"

// Release is one held line.
type Release struct {
	Room string `json:"room"`
	Line string `json:"line"`
	Text string `json:"text"`
	// Slot is what the words are: "" a line, "ask" a question, "answer/<ask line>" the answer to one. A new card of a
	// chat takes the place of the waiting one of its slot only.
	Slot string `json:"slot,omitempty"`
}

// ReleaseCard is a held line with its card's words, in the owner's language, and who reads the chat now.
type ReleaseCard struct {
	Release
	Title, Send, Keep string
	Readers           []string
}

// Words releases or drops held words. Both do nothing for a line that has left or is not there.
type Words interface {
	// Card is the card of a held line as it reads now; false when its chat is gone.
	Card(ctx context.Context, held Release) (ReleaseCard, bool, error)
	Release(ctx context.Context, line string) error
	Drop(ctx context.Context, line string) error
}

// releasePayload is a release card's payload.
type releasePayload struct {
	Release *Release `json:"release"`
	Readers []string `json:"readers,omitempty"`
}

// releaseOf is the held line r is the card of, nil for any other decision.
func releaseOf(r managerstore.ExternalDecision) *Release {
	if r.Source != InternalSource || !strings.HasPrefix(r.DedupeKey, releaseKeyPrefix) {
		return nil
	}
	var p releasePayload
	if json.Unmarshal(r.Payload, &p) != nil {
		return nil
	}
	return p.Release
}

func releaseKey(held Release) string { return releaseKeyPrefix + held.Room + "/" + held.Line }

// releaseUpsert is the upsert that shows card c.
func releaseUpsert(c ReleaseCard) UpsertRequest {
	// A permission: it takes one of its own answers, so that no app offers another in words.
	card := Card{Title: clipRunes(c.Title, maxTitle), Summary: clipRunes(c.Text, maxSummary), Category: "permission",
		Recommend: releaseSend, Actions: []Action{{ID: releaseSend, Label: c.Send, Style: "primary", OnPick: PickRelease},
			{ID: releaseKeep, Label: c.Keep, Style: "secondary", OnPick: PickDismiss}}}
	if c.Send == "" {
		card.Recommend = releaseKeep
		card.Actions = card.Actions[1:]
	}
	payload, _ := json.Marshal(releasePayload{Release: &c.Release, Readers: c.Readers})
	raw, _ := json.Marshal(card)
	sum := sha256.Sum256(append(raw, payload...))
	return UpsertRequest{StateHash: hex.EncodeToString(sum[:16]), Card: card, Payload: payload, ExternalRef: c.Room,
		ResumePolicy: ResumeNone}
}

// AskRelease puts a held line's card in the owner's queue, or refreshes it.
func (d *Domain) AskRelease(ctx context.Context, c ReleaseCard) (UpsertResult, error) {
	return d.Upsert(ctx, InternalSource, releaseKey(c.Release), releaseUpsert(c))
}

// Held are the held lines whose cards still wait for the owner.
func (d *Domain) Held(ctx context.Context) ([]Release, error) {
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	rows, err := st.ExternalDecisions(ctx, []string{StatePending, StateSnoozed}, time.Time{}, 0)
	if err != nil {
		return nil, err
	}
	var out []Release
	for _, r := range rows {
		if held := releaseOf(r); held != nil {
			out = append(out, *held)
		}
	}
	return out, nil
}

// WithdrawRelease takes a held line's card back: the words were handled elsewhere or replaced.
func (d *Domain) WithdrawRelease(ctx context.Context, held Release) error {
	_, err := d.Withdraw(ctx, InternalSource, releaseKey(held), WithdrawRequest{Resolution: WithdrawObsolete})
	return err
}

// checkRelease refuses sending words whose card reads differently now, and shows the card anew.
func (d *Domain) checkRelease(ctx context.Context, st Store, in ResolveRequest) *Error {
	r, ok, err := st.ExternalDecision(ctx, in.ID)
	if err != nil || !ok || in.ActionID != releaseSend || d.d.Words == nil {
		return nil // pick answers for those
	}
	held := releaseOf(r)
	if held == nil || effective(r, d.now()) != StatePending || in.ExpectedStateHash != r.StateHash {
		return nil
	}
	now, there, err := d.d.Words.Card(ctx, *held)
	if err != nil {
		return newError(http.StatusServiceUnavailable, CodeUnavailable, "the shared chat cannot be read; try again")
	}
	if !there || releaseUpsert(now).StateHash == r.StateHash {
		return nil
	}
	shown, err := d.AskRelease(ctx, now)
	if err != nil {
		return newError(http.StatusServiceUnavailable, CodeUnavailable, "the card cannot be shown anew; try again")
	}
	e := newError(http.StatusConflict, CodeStateChanged, "the decision changed since it was shown; look at it again")
	e.Decision = &shown.Decision
	return e
}

// releases carries the picks on release cards to their chats, each until the chat has taken it.
func (d *Domain) releases(ctx context.Context, st Store, rows []managerstore.ExternalDecision) {
	if d.d.Words == nil {
		return
	}
	for _, r := range rows {
		held := releaseOf(r)
		var err error
		switch r.State {
		case StateCompleted:
			err = d.d.Words.Release(ctx, held.Line)
		case StateDismissed:
			err = d.d.Words.Drop(ctx, held.Line)
		}
		if err != nil {
			d.d.Logf("decisions: %s: %v", r.ID, err)
			continue
		}
		now := d.now()
		err = st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
			cur, ok, err := tx.Decision(r.ID)
			if err != nil || !ok || cur.Epoch != r.Epoch || cur.DispatchStatus != deliveryPending {
				return err
			}
			cur.DispatchStatus, cur.DispatchedAt = deliveryDelivered, &now
			return tx.UpdateDecision(cur)
		})
		if err != nil {
			d.d.Logf("decisions: record the release of %s: %v", r.ID, err)
		}
	}
}

// RoomsWaiting are the shared chats with a question or held words that wait for the owner.
func (d *Domain) RoomsWaiting(ctx context.Context) (map[string]bool, error) {
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	rows, err := st.ExternalDecisions(ctx, []string{StatePending, StateSnoozed}, time.Time{}, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows {
		if roomRef(r.Source, r.ExternalRef) {
			out[r.ExternalRef] = true
		}
	}
	return out, nil
}

// roomRef reports that ref names a shared chat, as the decisions of a chat's conversation do.
func roomRef(source, ref string) bool {
	return source == InternalSource && strings.HasPrefix(ref, "room_")
}
