package inbox

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// A plugin connector's kinds reach the prompt item in its own words (the round says them: InboxSource.Kinds).
func TestExtensionKindDescriptions(t *testing.T) {
	h := newInboxHub(t)
	h.srcMu.Lock()
	h.kinds["examplenotes/shared"] = "Example Notes 里有人共享了一篇笔记给用户"
	h.srcMu.Unlock()
	it := &InboxItem{Source: "examplenotes", Kind: "shared", Context: "（正文）", Connector: &InboxConnector{}}
	if got := prompts.RenderInboxItem(h.promptItemIn(it, "")); !strings.HasPrefix(got, "Type: Example Notes 里有人共享了一篇笔记给用户\n") {
		t.Fatalf("%q", got)
	}
	// From a round: the source's kinds are kept for its items.
	h.in.kinds["example/review_requested"] = "示例：有人请用户 review"
	h.addConnector(&inboxConnector{}, false)
	h.collectInbox(context.Background(), roundPoll)
	if got := h.kindWords("example", "review_requested"); got != "示例：有人请用户 review" {
		t.Fatalf("from a round: %q", got)
	}
}
