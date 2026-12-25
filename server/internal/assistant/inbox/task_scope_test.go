package inbox

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

func TestInboxScopeOf(t *testing.T) {
	for _, c := range []struct {
		name string
		it   InboxItem
		repo string
	}{
		{"repo tag", InboxItem{Source: "github", Connector: &InboxConnector{Tags: []connector.Tag{{Key: "repo", Value: "Example/Project"}}}}, "example/project"},
		{"thread only", InboxItem{Source: "github", Connector: &InboxConnector{Thread: "example/project#4"}}, "example/project"},
		{"thread of another source", InboxItem{Source: "mail", Connector: &InboxConnector{Thread: "example/project#4"}}, ""},
		{"none", InboxItem{}, ""},
	} {
		repo := Repository(&c.it)
		if repo != c.repo {
			t.Errorf("%s: repository %q, want %q", c.name, repo, c.repo)
		}
	}
}
