package history

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReceiptIsScopedAndSurvivesDecisionChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	text := prompts.RenderDecisionWake(prompts.DecisionResumeWake, "Continue.")
	key := prompts.DecisionReceiptID(text)
	if key == "" {
		t.Fatal("missing envelope identity")
	}
	for _, answer := range []string{"Wait", "Reopened"} {
		if err := store.PutTranscriptReceipt(ctx, "box", "chat", key, proto.TranscriptReceipt{Decisions: []proto.ResumedDecision{{ID: "odc_example", Answer: answer}}}); err != nil {
			t.Fatal(err)
		}
	}
	clipped := strings.TrimSuffix(text, "\nContinue.")
	page := Page{Items: []proto.Item{
		{ID: "m", Role: "user", Kind: "text", Text: text},
		{ID: "u", Role: "user", Kind: "text", Text: prompts.ProtectUserMessage(text)},
		{ID: "p", Role: "user", Kind: "text", Text: clipped, FullSize: len(text)},
	}}
	other := Receipts{Store: store, Machine: "box", Session: "other"}
	if other.Attach(ctx, page.Items) || other.Item(ctx, page.Items[0]).Receipt != nil {
		t.Fatal("receipt escaped its session")
	}
	receipts := Receipts{Store: store, Machine: "box", Session: "chat"}
	if single := receipts.Item(ctx, page.Items[0]); single.Receipt == nil || page.Items[0].Receipt != nil {
		t.Fatal("single-item projection lost a receipt or changed its source")
	}
	receipts.Attach(ctx, page.Items)
	if page.Items[0].Receipt == nil || page.Items[0].Receipt.Decisions[0].Answer != "Wait" || page.Items[1].Receipt != nil {
		t.Fatal("incorrect receipt or provenance")
	}
	if in := prompts.DisplayInjection(page.Items[2]); in == nil || len(in.Decisions) != 1 || in.Decisions[0].Answer != "Wait" || page.Items[2].Text != clipped {
		t.Fatalf("clipped preview lost its full decision receipt: %+v", in)
	}
	if err := store.PutConversationDeletion(ctx, "box", "chat", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if records, err := store.TranscriptReceipts(ctx, "box", "chat", []string{key}); err != nil || len(records) > 0 {
		t.Fatal("deleted conversation retained a receipt")
	}
}
