package knowledge

import (
	"context"
	"slices"
	"testing"

	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
)

func TestWorkIsRecognizedByItsRepositoryElseByItsWords(t *testing.T) {
	t.Parallel()
	repos := []engine.Repository{
		{ID: "repo:persona", Names: []string{"persona", "desk", "example/desk"}},
		{ID: "repo:server", Names: []string{"server", "billing_server"}},
		{ID: "repo:kanban", Names: []string{"kanban", "crew_kanban", "看板"}},
		{ID: "repo:gateway", Names: []string{"gateway"}},
		{ID: "repo:fork-a", Names: []string{"sandbox"}},
		{ID: "repo:fork-b", Names: []string{"sandbox"}},
	}
	origin := func(o string) func(context.Context) string { return func(context.Context) string { return o } }
	for _, c := range []struct {
		name  string
		place Place
		want  []string
	}{
		{"a repository named", Place{Named: []string{"Desk"}, Origin: origin("code.example.com/x/billing_server"), Texts: []string{"gateway"}}, []string{"repo:persona"}},
		{"by id", Place{Named: []string{"repo:kanban"}}, []string{"repo:kanban"}},
		{"its remote by owner and name", Place{Origin: origin("github.com/example/desk"), Texts: []string{"gateway"}}, []string{"repo:persona"}},
		{"its remote by name", Place{Origin: origin("code.example.com/team/billing_server")}, []string{"repo:server"}},
		{"an account's remote", Place{Origin: origin("account-0a1b@host/team/crew_kanban")}, []string{"repo:kanban"}},
		{"a remote nothing is called", Place{Origin: origin("github.com/other/thing"), Texts: []string{"Fix the gateway."}}, []string{"repo:gateway"}},
		{"a name two pages have settles nothing", Place{Origin: origin("github.com/other/sandbox"), Texts: []string{"kanban"}}, []string{"repo:kanban"}},
		{"the three most mentioned words", Place{Texts: []string{"billing_server, billing_server; 看板 看板 看板", "gateway and persona-manager, kanban", "desk"}},
			[]string{"repo:kanban", "repo:server", "repo:gateway"}},
		{"qualified repository in prose", Place{Texts: []string{"Review Example/Desk."}}, []string{"repo:persona"}},
		{"a path on the computer names nothing", Place{Texts: []string{"Never touch ~/.desk, /srv/desk/data, ./gateway or (../kanban)."}}, nil},
		{"relative and drive paths", Place{Texts: []string{"Fix projects/x/desk and C:\\src\\gateway, then 看板."}}, []string{"repo:kanban"}},
		{"a file under a relative folder", Place{Texts: []string{"Fix gateway/main.go."}}, nil},
		{"and a URL", Place{Texts: []string{"See https://example.com/team/billing_server."}}, []string{"repo:server"}},
		{"nothing", Place{Texts: []string{"Reply to the mail."}}, nil},
	} {
		if got := recognize(t.Context(), repos, c.place); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
