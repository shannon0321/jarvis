package gates

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLarkSummaryShowsMessageContextNotInternalFields(t *testing.T) {
	t.Parallel()
	calls := []Call{
		{Method: "POST", Path: "/conversations/oc_1/messages", Body: `{"text":"I will check the build","clientId":"internal-client","expectedSenderId":"internal-sender"}`},
		{Method: "POST", Path: "/messages/om_1/replies", Body: `{"text":"I will check it too","replyMode":"thread"}`},
	}
	contexts := []larkCardContext{
		{OK: true, Chat: "Release Room"},
		{OK: true, Chat: "Release Room", ReplySender: "Example User", ReplyText: "Can we ship on Friday?", InTopic: true},
	}
	s := larkSummaryWithContext(nil, calls, contexts, i18n.En)
	for _, want := range []string{"Send a message to “Release Room”", "I will check the build", "Reply to Example User", "Can we ship on Friday?", "(in a topic)", "I will check it too"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	for _, unwanted := range []string{"clientId", "expectedSenderId", "replyMode", "/conversations/oc_1/messages", "/messages/om_1/replies", "internal-client", "internal-sender"} {
		if strings.Contains(s, unwanted) {
			t.Errorf("summary exposes %q:\n%s", unwanted, s)
		}
	}
}

func TestLarkSummaryMetadataFailureKeepsOldSummary(t *testing.T) {
	t.Parallel()
	calls := []Call{{Method: "POST", Path: "/messages/om_1/replies", Body: `{"text":"hello","clientId":"internal"}`}}
	s := larkSummaryWithContext(nil, calls, []larkCardContext{{}}, i18n.En)
	for _, want := range []string{"POST /messages/om_1/replies", `"text": "hello"`, `"clientId": "internal"`} {
		if !strings.Contains(s, want) {
			t.Errorf("fallback lacks %q:\n%s", want, s)
		}
	}
}

func TestLarkCardContextFromReadOnlyCLI(t *testing.T) {
	t.Parallel()
	gate := New(Dependencies{LarkPolicy: LarkDependencies{ReadCLI: func(_ context.Context, _ *proto.LarkCLI, path string) ([]byte, error) {
		switch path {
		case "/open-apis/im/v1/chats/oc_1":
			return []byte(`{"chat":{"name":"Release Room"}}`), nil
		case "/open-apis/im/v1/messages/om_1":
			return []byte(`{"message":{"chat_id":"oc_1","thread_id":"omt_1","sender":{"name":"Example User"},"body":{"content":"{\"text\":\"Can we ship on Friday?\"}"}}}`), nil
		default:
			return nil, errors.New("unexpected metadata path")
		}
	}}})
	calls := []Call{{Method: "POST", Path: "/messages/om_1/replies", Body: `{"text":"yes"}`}}
	got := gate.larkCardContexts(context.Background(), proto.AssistantLark{}, calls)[0]
	if !got.OK || got.Chat != "Release Room" || got.ReplySender != "Example User" || got.ReplyText != "Can we ship on Friday?" || !got.InTopic {
		t.Fatalf("unexpected context: %+v", got)
	}
	summary, ok := larkMessageSummary(Call{Method: "POST", Path: "/messages/om_1/replies", Body: `{"text":"yes"}`}, got, i18n.En)
	if !ok || !strings.Contains(summary, "Release Room") || !strings.Contains(summary, "Can we ship on Friday?") {
		t.Fatalf("summary: %q", summary)
	}
}

func TestLarkCardContextFailureFallsBack(t *testing.T) {
	t.Parallel()
	gate := New(Dependencies{LarkPolicy: LarkDependencies{ReadCLI: func(context.Context, *proto.LarkCLI, string) ([]byte, error) {
		return nil, errors.New("CLI unavailable")
	}}})
	calls := []Call{{Method: "POST", Path: "/conversations/oc_1/messages", Body: `{"text":"hello"}`}}
	got := gate.larkCardContexts(context.Background(), proto.AssistantLark{}, calls)[0]
	if got.OK {
		t.Fatalf("missing CLI unexpectedly produced metadata: %+v", got)
	}
}
