package extwire

import (
	"slices"
	"testing"
)

func TestAChannelAdapterScopeNamesOneValidAdapter(t *testing.T) {
	t.Parallel()
	scopes := []string{"inbox.ingest", "outbox.dispatch:team-bot", "outbox.dispatch:mail.bridge"}
	if !ValidDeviceScopes(scopes) {
		t.Fatal("valid adapter scopes were rejected")
	}
	for _, example := range [][]string{
		{ScopeChannelAdapter}, {"outbox.dispatch:*"}, {"outbox.dispatch:other/adapter"}, {"outbox.dispatch:Team"},
		{"outbox.dispatch:team-bot", "outbox.dispatch:team-bot"},
	} {
		if ValidDeviceScopes(example) {
			t.Errorf("invalid adapter scopes accepted: %v", example)
		}
	}
	if got := ChannelAdapters(scopes); !slices.Equal(got, []string{"team-bot", "mail.bridge"}) {
		t.Errorf("inbox adapter identities: %v", got)
	}
}
