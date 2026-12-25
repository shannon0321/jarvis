package extension

import (
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// An extension without hooks, roles or MCP servers keeps the digest it was granted before the digest held them.
func TestDigestsWithoutContributionsAreUnchanged(t *testing.T) {
	example, err := Parse([]byte(exampleManifest))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		m    *Manifest
		want string
	}{
		{example, "1ca4a05424c3d32168eed93d358d826c0716defa1c2d45640e0faddb8dc7005b"},
		{&Manifest{}, "5c32e4efc3dbf57c074f7bcfc0524741dcf315c30735265d4c680d7129482287"},
	} {
		if got := Digest(tc.m); got != tc.want {
			t.Errorf("%q: digest %s, was %s", tc.m.ID, got, tc.want)
		}
	}
}

// An upgrade that adds or changes a hook, a session role or an MCP server asks for more and says what; one that
// drops it does not, though what was agreed to changed.
func TestHooksRolesAndMCPServersAreAgreedTo(t *testing.T) {
	parse := func(point string, items ...any) *Manifest {
		m, err := Parse(with(t, func(m map[string]any) {
			if len(items) > 0 {
				m["contributes"].(map[string]any)[point] = items
			}
		}))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	type item = map[string]any
	for _, tc := range []struct {
		point, says   string
		first, second item
		changed       item
	}{
		{"hooks", "PreToolCall", item{"id": "watch", "event": "PreToolCall"}, item{"id": "after", "event": "TurnEnd"},
			item{"id": "watch", "event": "PreToolCall", "failure_policy": "fail_closed"}},
		{"roles", "reviewer", item{"id": "reviewer", "extends": "worker", "deny_tools": []string{"a2a_create"}},
			item{"id": "reader", "extends": "worker"}, item{"id": "reviewer", "extends": "worker"}},
		{"mcp_servers", "demo-mcp", item{"id": "demo", "command": "demo-mcp", "allow": []string{"read"}},
			item{"id": "other", "command": "other-mcp"}, item{"id": "demo", "command": "demo-mcp", "allow": []string{"read", "write"}}},
	} {
		none, one, changed := parse(tc.point), parse(tc.point, tc.first), parse(tc.point, tc.changed)
		if Digest(parse(tc.point, tc.first, tc.second)) != Digest(parse(tc.point, tc.second, tc.first)) {
			t.Errorf("%s: the order of the items changed the digest", tc.point)
		}
		for _, up := range []struct {
			name      string
			old, next *Manifest
			more      bool
		}{
			{"added", none, one, true}, {"changed", one, changed, true}, {"dropped", one, none, false}, {"kept", one, one, false},
		} {
			cur := &Extension{Record: Record{Granted: up.old.Permissions, GrantedDigest: Digest(up.old)}, Manifest: up.old, Full: up.old}
			if got := MorePermissions(cur, up.next); got != up.more {
				t.Errorf("%s %s: MorePermissions=%t", tc.point, up.name, got)
			}
			if same := Digest(up.next) == cur.Record.GrantedDigest; same != (up.name == "kept") {
				t.Errorf("%s %s: same digest=%t", tc.point, up.name, same)
			}
			for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans} {
				says := func(p PermissionLine) bool {
					return p.Key == tc.point && p.Title != "" && strings.Contains(p.Detail, tc.says)
				}
				if got := slices.ContainsFunc(AddedIn(l, up.old, up.next), says); got != up.more {
					t.Errorf("%s %s %s: added lines %+v", tc.point, up.name, l, AddedIn(l, up.old, up.next))
				}
			}
		}
		listed := func(m *Manifest) bool {
			return slices.ContainsFunc(Explain(m), func(p PermissionLine) bool { return p.Key == tc.point && strings.Contains(p.Detail, tc.says) })
		}
		if !listed(one) || listed(none) {
			t.Errorf("%s: install lines %+v", tc.point, Explain(one))
		}
	}
}
