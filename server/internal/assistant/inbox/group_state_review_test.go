package inbox

// Review tests for the grouping connector's read/replied state reports (inbox_group_state.go
// "Following up", "Read and replied state from a grouping connector").

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

// A "replied" report that is Persona's own confirmed reply, not the user's: the source cannot tell them apart, so the
// manager must (settleThing's ownSend guard). The event keeps waiting on the other side, with no self_replied step and
// no note to the conversation.
func TestInboxGroupStateOwnSendIsNotTheUsersReply(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-own-send")
	// What a confirmed reply leaves: waiting on the other side, SentOf = the item's Last.
	it.SentOf = it.Last
	beforeChain := len(it.Chain)
	report := inboxGroupStateReport(it, false, connector.DoneReplied)

	rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	if len(rest) != 0 {
		t.Fatalf("state reports left as ordinary things: %+v", rest)
	}
	if len(changed) != 0 {
		t.Fatalf("Persona's own reply was taken as the user's: %+v", changed)
	}
	if !it.open() {
		t.Fatal("own reply filed the item")
	}
	if len(it.Chain) != beforeChain || len(inboxGroupStateSelfReplies(it)) != 0 {
		t.Fatalf("a self_replied step was recorded for Persona's own reply: %+v", it.Chain)
	}
}

// The user's reply after Persona's own (a new incoming message cleared SentOf) is theirs and is recorded.
func TestInboxGroupStateSelfRepliedAfterOwnSend(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-after-own-send")
	it.SentOf = "m9" // the previous, incoming position Persona answered
	report := inboxGroupStateReport(it, false, connector.DoneReplied)

	rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	requireInboxGroupStateChange(t, rest, changed, it)
	if len(inboxGroupStateSelfReplies(it)) != 1 {
		t.Fatalf("the user's reply was not recorded: %+v", it.Chain)
	}
}

// A row that cannot be written gives the item back what it held, and the next round (the connector hands the state
// again) applies it once.
func TestInboxGroupStateSaveFailureIsUndoneAndRetried(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-save-fails")
	beforeChain := len(it.Chain)
	report := inboxGroupStateReport(it, false, connector.DoneReplied)
	src := inboxGroupStateTestSource()
	src.Things = []connector.InboxThing{report}
	round := assistantwire.InboxRound{Epoch: "state-save-fails", Seq: 1, Round: roundPoll,
		Names: map[string]string{src.ID: src.Name}, Sources: []assistantwire.InboxSource{src}}

	h.st.writeFails(true)
	if err := h.Collect(context.Background(), round); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	h.mu.Lock()
	open, doneBy, chain := it.open(), it.DoneBy, len(it.Chain)
	h.mu.Unlock()
	if !open || doneBy != "" || chain != beforeChain {
		t.Fatalf("a failed save was left in memory: open=%v done_by=%q chain=%d/%d", open, doneBy, chain, beforeChain)
	}

	h.st.writeFails(false)
	round.Seq = 2
	if err := h.Collect(context.Background(), round); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	h.mu.Lock()
	open, doneBy = it.open(), it.DoneBy
	replies := len(inboxGroupStateSelfReplies(it))
	h.mu.Unlock()
	if open || doneBy != connector.DoneReplied || replies != 1 {
		t.Fatalf("the retried state was not applied once: open=%v done_by=%q replies=%d", open, doneBy, replies)
	}
	if !h.st.saved(it.ID) {
		t.Fatal("the retried state was not saved")
	}
}

// Reading a conversation after replying from a notification leaves its recorded reply intact.
func TestInboxGroupStateReadAfterRepliedPreservesHistory(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-replied-then-read")
	replied := inboxGroupStateReport(it, false, connector.DoneReplied)
	read := inboxGroupStateReport(it, true, "")
	if _, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{replied}); len(changed) != 1 {
		t.Fatalf("the reply was not applied: %+v", changed)
	}
	_, _ = h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{read})
	if len(inboxGroupStateSelfReplies(it)) != 1 {
		t.Fatalf("self_replied entries = %+v", it.Chain)
	}
}

// After Persona sends a confirmed reply the chat is no longer unread, so the connector reports the event read at the
// same position (its own rule). That is not the owner reading in the source: Read is set, but the event keeps waiting
// on the other side, with no self_read note and no wake.
func TestInboxGroupStateOwnSendReadIsNotTheOwnersRead(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-own-send-read")
	it.SentOf = it.Last
	report := inboxGroupStateReport(it, true, "")

	_, _ = h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	if !it.Read {
		t.Fatalf("the read of Persona's own reply was not recorded: %+v", it)
	}
	if !it.open() {
		t.Fatal("the own-send read filed the item")
	}
}
