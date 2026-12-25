package terminal

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

func TestCodexApprovalReopensAfterAConfirmedDisappearance(t *testing.T) {
	t.Parallel()
	dialog := &screen.CodexApprovalDialog{Rev: "revision", Options: []screen.CodexOption{{Key: "1", Label: "Proceed"}}}
	pane := &scriptedPane{screens: []screen.CodexScreen{
		{View: screen.CodexTranscript}, {View: screen.CodexApproval, Approval: dialog},
		{View: screen.CodexTranscript}, {View: screen.CodexComposer}, {View: screen.CodexApproval, Approval: dialog},
	}}
	driver := testTerminal(pane)
	clock := driver.clock.(*stepClock)
	clock.now = time.Unix(200, 0)
	var cards Cards
	pagers := 0
	reader := approvalObservation{func(ctx context.Context, pane string) (*screen.CodexApprovalDialog, bool) {
		return driver.ReadApproval(ctx, pane, &cards, func(string) { pagers++ })
	}}
	sessions := map[string]CardSession{"session": {Pane: "pane", Kind: "codex", Status: proto.StatusBlocked}}
	collect := func() []Card { return cards.Collect(t.Context(), sessions, true, clock.Now(), time.Minute, reader) }

	first := collect()
	if len(first) != 1 || !cards.HasApproval("session") {
		t.Fatalf("initial observation = %+v", first)
	}
	cards.Dismiss("session", first[0].Interaction.ID, clock.Now())
	if got := cards.Visible([]proto.Interaction{first[0].Interaction}, clock.Now()); len(got) != 0 {
		t.Fatalf("dismissed approval is visible: %+v", got)
	}
	if got := collect(); len(got) != 0 || !cards.HasApproval("session") {
		t.Fatalf("a pager hid information about the known approval: %+v", got)
	}
	if got := collect(); len(got) != 0 || cards.HasApproval("session") {
		t.Fatalf("the confirmed empty composer still has an approval: %+v", got)
	}
	opened := collect()
	if len(opened) != 1 || opened[0].Interaction.ID != first[0].Interaction.ID {
		t.Fatalf("reopened identity = %+v", opened)
	}
	if got := cards.Visible([]proto.Interaction{opened[0].Interaction}, clock.Now()); len(got) != 1 || pagers != 1 || !slices.Equal(pane.keys, []string{"q"}) {
		t.Fatalf("reopened visibility = %+v, pager closures = %d, keys = %v", got, pagers, pane.keys)
	}
}

type approvalObservation struct {
	read func(context.Context, string) (*screen.CodexApprovalDialog, bool)
}

func (r approvalObservation) ReadApproval(ctx context.Context, pane string) (*screen.CodexApprovalDialog, bool) {
	return r.read(ctx, pane)
}

func TestCodexAnswerConfirmationAcceptsTheNativeQueueOnlyWhenAllowed(t *testing.T) {
	t.Parallel()
	pane := &scriptedPane{screens: []screen.CodexScreen{{Queued: []string{"send_user_message_question_reply"}}}}
	driver := testTerminal(pane)
	driver.confirm = 2 * time.Millisecond

	if err := driver.ConfirmAnswer(t.Context(), "pane", false, func() bool { return true }); err == nil || len(pane.screens) != 1 {
		t.Fatalf("overlay accepted an open question: %v", err)
	}
	if err := driver.ConfirmAnswer(t.Context(), "pane", true, func() bool { return true }); err != nil || len(pane.screens) != 0 {
		t.Fatalf("queued reply was not confirmed: %v", err)
	}
}
