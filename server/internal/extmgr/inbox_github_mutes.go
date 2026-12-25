package extmgr

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

// ---- GitHub's muted repositories ----
//
// GitHub's settings page (and older apps) kept muted repositories in its options ("muted_repos"). They are the
// inbox's mutes of source github, tag repo (the manager's): the ones kept in its options are moved over once
// (githubMutes, when the manager connects).

const githubMutedRepos = "muted_repos"

// githubMutes moves the repositories GitHub's options still mute into the inbox's mutes and empties them there.
func (h *Manager) githubMutes(ctx context.Context) {
	o, ok := connector.As[connector.Options](h.connectorOf("github"))
	if !ok {
		return
	}
	var opts map[string]json.RawMessage
	var repos []string
	if json.Unmarshal(o.Options(), &opts) != nil || json.Unmarshal(opts[githubMutedRepos], &repos) != nil || len(repos) == 0 {
		return
	}
	if err := h.callAssistant(ctx, assistantwire.MethodInboxRepoMutes, assistantwire.InboxRepoMutes{Source: "github", Set: true, Add: true,
		Repos: repos}, nil); err != nil {
		h.logf("inbox: github's muted repositories: %v", err)
		return
	}
	opts[githubMutedRepos] = json.RawMessage(`[]`)
	raw, _ := json.Marshal(opts)
	if err := h.applyConnectorOptions(ctx, "github", raw); err != nil {
		h.logf("inbox: github's muted repositories moved, its options kept them: %v", err)
	}
}
