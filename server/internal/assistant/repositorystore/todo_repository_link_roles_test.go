package repositorystore

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	repository "github.com/shannon0321/jarvis/server/internal/repositorywire"
)

// A title-less PUT that carries an explicit delivery role must switch a stored reference link back to delivery;
// NormalizeLink stores delivery as the empty value, so only the raw input can distinguish this from a role-less
// older-client edit (P1 review finding on PR #12395).
func TestSetTodoRepositoryLinksExplicitDeliveryRoleReplacesReference(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	identity, _ := repository.Parse("https://github.com/example/web", "")
	catalog := repository.Catalog{Revision: 1, Repositories: []repository.CatalogEntry{{Identity: identity, ID: "web"}}}
	if err := d.PutSetting(ctx, repository.CatalogKey, catalog); err != nil {
		t.Fatal(err)
	}
	row := managerstore.TodoRow{ID: "role-edit", Title: "Work", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := d.CreateTodo(ctx, row); err != nil {
		t.Fatal(err)
	}
	url := identity.CanonicalURL + "/pull/7"
	imported, changed, err := d.ImportTodoRepositoryLinkDetails(ctx, row.ID,
		[]repository.LinkInput{{URL: url, Title: "Keep this title", Role: repository.LinkRoleReference}}, "explicit")
	if err != nil || !changed {
		t.Fatal(imported, changed, err)
	}
	repoID := imported.Repositories[0].RepoID

	// A role-less older-client edit must keep the stored reference role and the title.
	kept, err := d.SetTodoRepositoryLinks(ctx, row.ID, repoID, repository.LinksInput{
		ExpectedRevision: &imported.Revision,
		Links:            []repository.LinkInput{{URL: url}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := kept.Repositories[0].Links[0]; got.Role != repository.LinkRoleReference || got.Title != "Keep this title" {
		t.Fatalf("role-less edit changed metadata: %+v", got)
	}

	// The explicit title-less switch back to delivery must take effect while the title stays preserved.
	switched, err := d.SetTodoRepositoryLinks(ctx, row.ID, repoID, repository.LinksInput{
		ExpectedRevision: &kept.Revision,
		Links:            []repository.LinkInput{{URL: url, Role: repository.LinkRoleDelivery}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := switched.Repositories[0].Links[0]; got.Role != "" || got.Title != "Keep this title" {
		t.Fatalf("explicit delivery role did not replace reference: %+v", got)
	}
}
