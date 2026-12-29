package proto

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A pattern matches a home as the node names it (every link followed), however the user spelled the folders before
// its first glob: ~/ of a home reached through a link, or a path through a link of its own.
func TestCodexHomePatternsMatchHomesAsTheNodeNamesThem(t *testing.T) {
	links := map[string]string{"/home/me/.automation": "/data/me/.automation", "/srv/link": "/srv/real"}
	resolve := func(p string) string {
		for link, real := range links {
			if p == link || strings.HasPrefix(p, link+"/") {
				return real + strings.TrimPrefix(p, link)
			}
		}
		return p
	}
	got := CodexHomePatterns([]string{" ~/.automation/* ", "/srv/link/bots/", "*sidecar*", "", "~/", "/srv/link/bots"}, "/home/me", resolve)
	want := []string{"/data/me/.automation/*", "/srv/real/bots", "*sidecar*"}
	if !slices.Equal(got, want) {
		t.Fatalf("patterns %v, want %v", got, want)
	}
	if got := CodexHomePatterns(nil, "/home/me", resolve); got == nil || len(got) != 0 {
		t.Fatalf("no patterns must be [] (node.configure's null leaves them): %#v", got)
	}

	c := CodexConfig{LegacyHome: "/data/me/.automation/own", BlockedHomes: want}
	for home, blocked := range map[string]bool{
		"/data/me/.automation/bot/.codex": true,
		"/srv/real/bots/a/.codex":         true,
		"/opt/x/my-sidecar-home":          true,
		"/data/me/.codex":                 false,
		"/srv/link/bots/a":                false, // homes are always named with their links followed
		"/data/me/.automation/own":        false, // the computer's own default home is never blocked
		"":                                false,
	} {
		if c.HomeBlocked(filepath.FromSlash(home)) != blocked {
			t.Errorf("%q blocked: want %v", home, blocked)
		}
	}
}

func TestInventoryWildcardAliases(t *testing.T) {
	for _, pattern := range []string{"/data/*/bots/*", "/home/*/bots/*"} {
		for _, dir := range []string{"/data/me/bots/one", "/home/me/bots/one", "~/bots/one"} {
			c := CodexConfig{LegacyHome: "/data/me/own", BlockedHomes: []string{pattern}, Homes: []string{dir}}
			if got := c.WithoutBlockedHomesOn("/home/me", "/data/me"); len(got.Homes) != 0 {
				t.Errorf("%s exposed %s", pattern, dir)
			}
		}
	}
}

func TestWithoutBlockedHomesKeepsTheRestAndCloneShares(t *testing.T) {
	c := CodexConfig{BlockedHomes: []string{"/srv/bots/*"}, LegacyHome: "/home/me/.codex",
		Homes:   []string{"/home/me/.codex", "/srv/bots/a"},
		Servers: []CodexServer{{ID: "a", Home: "/srv/bots/a"}, {ID: "own", Home: "/home/me/.codex"}},
		Joined:  map[string]string{"x": "own"}}.WithUsageHomes([]string{"/home/me/.codex", "/srv/bots/a"}, []CodexServer{{ID: "a", Home: "/srv/bots/b", Endpoint: "ws://127.0.0.1:1"}})
	got := c.WithoutBlockedHomes()
	if !slices.Equal(got.Homes, []string{"/home/me/.codex"}) || got.UsageHomes == nil || !slices.Equal(*got.UsageHomes, []string{"/home/me/.codex"}) || len(got.Servers) != 1 || got.Servers[0].ID != "own" || got.Joined["x"] != "own" {
		t.Fatalf("pruned %+v", got)
	}
	if len(c.Homes) != 2 || len(*c.UsageHomes) != 3 || len(c.Servers) != 2 {
		t.Fatalf("pruning changed the original: %+v", c)
	}
	if none := (CodexConfig{Homes: []string{"/srv/bots/a"}}).WithoutBlockedHomes(); len(none.Homes) != 1 {
		t.Fatalf("no patterns pruned %v", none.Homes)
	}
	clone := c.Clone()
	clone.BlockedHomes[0], clone.Homes[0], (*clone.UsageHomes)[0], clone.Joined["x"] = "changed", "changed", "changed", "changed"
	if c.BlockedHomes[0] == "changed" || c.Homes[0] == "changed" || (*c.UsageHomes)[0] == "changed" || c.Joined["x"] == "changed" {
		t.Fatalf("clone shares with the original: %+v", c)
	}
	if (CodexConfig{}).Clone().Joined == nil {
		t.Fatal("a clone's Joined must not be nil")
	}
}

func TestAgentFilterSourcesMatchTheThreadSource(t *testing.T) {
	f := AgentFilter{Sources: []string{"custom:sidecar-*", "mcp"}}
	for source, want := range map[string]bool{"custom:sidecar-bridge": true, "mcp": true, "custom:editor": false, "cli": false, "": false} {
		if got := f.Matches("codex", SessionMarks{Source: source}, "/home/me"); got != want {
			t.Errorf("source %q: %v, want %v", source, got, want)
		}
	}
	if (AgentFilter{Agents: []string{"claude"}, Sources: []string{"mcp"}}).Matches("codex", SessionMarks{Source: "mcp"}, "") {
		t.Error("a filter of other agents took the thread")
	}
}

func TestValidSourcePattern(t *testing.T) {
	for p, want := range map[string]bool{"custom:sidecar-*": true, "exec": true, "custom:?ot": true,
		"*": false, "**": false, "": false, " exec": false, "custom:[": false} {
		if ValidSourcePattern(p) != want {
			t.Errorf("%q: want %v", p, want)
		}
	}
}
