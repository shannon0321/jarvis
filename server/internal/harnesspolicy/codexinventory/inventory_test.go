package codexinventory

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBlockedReplacementDoesNotRestoreAnEarlierServerOrItsQuota(t *testing.T) {
	t.Parallel()
	kept := proto.CodexConfig{
		LegacyHome: "/data/me/own", BlockedHomes: []string{"/data/me/*"},
		Servers: []proto.CodexServer{{ID: "box", Home: "/retired", Endpoint: "unix:///retired"}},
		Joined:  map[string]string{"aaaaaaaa": "box"},
	}
	inputs := proto.CodexConfig{Homes: []string{"~/own"}, Servers: []proto.CodexServer{
		{ID: "box", Home: "/former", Endpoint: "unix:///former"},
		{ID: "box", Home: "~/blocked", Endpoint: "unix:///blocked"},
	}}
	got := kept.ConfigureInventory(inputs, "/home/me", "/data/me")
	if len(got.Servers) != 0 || got.UsageHomes == nil || !slices.Equal(*got.UsageHomes, []string{"~/own"}) || got.Joined["aaaaaaaa"] != "box" {
		t.Fatalf("configured inventory = %+v", got)
	}
	if kept.Servers[0].Home != "/retired" || inputs.Servers[0].Home != "/former" {
		t.Fatal("resolving the handoff mutated a source record")
	}
}
