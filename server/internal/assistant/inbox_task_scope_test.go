package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

func TestInboxStaleGitHubLinkIsCleared(t *testing.T) {
	ctx := context.Background()
	h := readyInboxHub(t)
	wrong, err := h.createTodo(ctx, "Session coverage wrap-up", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	right, err := h.createTodo(ctx, "Fix idle dots in example/project", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	stale, kept := githubIssueItem("github:stale"), githubIssueItem("github:kept")
	stale.TodoID, kept.TodoID = wrong.ID, right.ID
	putItems(t, h.Service, stale, kept)
	h.linkInboxTaskURLs(ctx)
	staleID, keptID := linkedTo(h.Service, stale), linkedTo(h.Service, kept)
	if staleID != "" || keptID != right.ID {
		t.Fatalf("stale=%q kept=%q", staleID, keptID)
	}
	if got := storedLink(t, h.st, stale.ID); got != "" || !h.st.saved(stale.ID) {
		t.Fatalf("the cleared link was not stored: %q", got)
	}
}

// githubIssueItem is a Needs you comment on issue example/project#12, as the GitHub connector files it.
func githubIssueItem(id string) *inbox.InboxItem {
	return &inbox.InboxItem{ID: id, Source: "github", Kind: inbox.KindMention, Tier: inbox.TierAction, Title: "Panes stay idle through a running turn",
		Sender: "reporter", Preview: "Still shows a grey dot while the agent works",
		Context: "reporter: Still shows a grey dot while the agent works", Last: "12", TriagedAt: "12", UpdatedAt: time.Now(),
		Connector: &inbox.InboxConnector{Thread: "example/project#12", URL: "https://github.com/example/project/issues/12",
			Tags: []connector.Tag{{Key: "repo", Value: "example/project", Name: "example/project"}}}}
}
