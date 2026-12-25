package repolinks

import (
	"context"
	"reflect"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

type associationStore struct {
	set      repositorywire.TaskSet
	imported []string
}

func (s *associationStore) TodoRepositories(context.Context, string) (repositorywire.TaskSet, error) {
	return s.set, nil
}

func (s *associationStore) SetTodoRepositories(context.Context, string, repositorywire.SetInput) (repositorywire.TaskSet, error) {
	panic("a read must not replace bindings")
}

func (s *associationStore) ImportTodoRepositoryLinks(_ context.Context, _ string, urls []string, source string) (repositorywire.TaskSet, bool, error) {
	if source != "legacy" {
		panic("unexpected import source")
	}
	s.imported = append(s.imported, urls...)
	if len(urls) == 0 {
		return s.set, false, nil
	}
	s.set.Revision++
	return s.set, true, nil
}

type routingProviders struct {
	Providers
	started <-chan struct{}
}

func (p routingProviders) Started() <-chan struct{} { return p.started }

func (routingProviders) ExtensionHost(address string) (string, bool) {
	if address == "https://git.example.com/example/project/issues/12" {
		return "git.example.com", true
	}
	return "", false
}

func emptyCatalog(context.Context) (repositorywire.Catalog, error) {
	return repositorywire.Catalog{}, nil
}

func TestLegacyReadReturnsCommittedRevision(t *testing.T) {
	t.Parallel()
	st := &associationStore{set: repositorywire.TaskSet{Revision: 7}}
	changed := 0
	d := New(Dependencies{
		Store:     func() Store { return st },
		Legacy:    func() LegacyStore { return st },
		Catalog:   emptyCatalog,
		Providers: routingProviders{},
		LegacyAddresses: func(context.Context, string) ([]string, error) {
			return []string{"https://github.com/example/project/pull/7", "unrelated prose"}, nil
		},
		Changed: func(context.Context) { changed++ },
		Manager: func() string { return "manager_example" },
	})
	out, err := d.Read(t.Context(), "todo_example")
	if err != nil || out.Revision != 8 || out.Manager != "manager_example" || changed != 1 {
		t.Fatalf("first read returned %+v, change count %d, error %v", out, changed, err)
	}
	if want := []string{"https://github.com/example/project/pull/7"}; !reflect.DeepEqual(st.imported, want) {
		t.Fatalf("legacy addresses imported = %v, want %v", st.imported, want)
	}
}

func TestLegacyImportWaitsForProviderInventory(t *testing.T) {
	t.Parallel()
	st := &associationStore{set: repositorywire.TaskSet{Revision: 3}}
	d := New(Dependencies{
		Store:     func() Store { return st },
		Legacy:    func() LegacyStore { return st },
		Catalog:   emptyCatalog,
		Providers: routingProviders{started: make(chan struct{})},
		LegacyAddresses: func(context.Context, string) ([]string, error) {
			return []string{"https://github.com/example/project/pull/7", "https://git.example.com/example/project/issues/12"}, nil
		},
		Manager: func() string { return "manager_example" },
	})
	out, err := d.Read(t.Context(), "todo_example")
	if err != nil || out.Revision != 3 || len(st.imported) != 0 {
		t.Fatalf("read before inventory returned %+v, imported %v, error %v", out, st.imported, err)
	}
}

func TestSavedProviderLinkCanBeUsedBeforeInventory(t *testing.T) {
	t.Parallel()
	address := "https://git.example.com/example/project/issues/12"
	source := repositorywire.SourceSnapshot{Identity: repositorywire.Identity{Provider: "ext:example/forge"}}
	link := repositorywire.TaskLink{CanonicalURL: address, Kind: "issue", Number: "12", Title: "Stored issue"}
	d := New(Dependencies{Providers: routingProviders{started: make(chan struct{})}})
	in := repositorywire.LinkInput{URL: address}
	_, route, err := d.routeLinkURL(linkSources{rows: func() []repositorywire.TaskRepository {
		return []repositorywire.TaskRepository{{SourceSnapshot: source, Links: []repositorywire.TaskLink{link}}}
	}}, &in)
	if err != nil || route != routeSaved || in.Resolved == nil || in.Resolved.Source != source ||
		!reflect.DeepEqual(in.Resolved.Link, link) {
		t.Fatalf("saved link resolved to %+v with route %d and error %v", in.Resolved, route, err)
	}
}
