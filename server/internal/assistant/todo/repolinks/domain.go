// Package repolinks associates a to-do with repositories and the issues and
// pull requests it names. Provider calls precede durable association writes.
package repolinks

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

const (
	providerAvailable = "available"
	providerOff       = "off"
	providerMissing   = "missing"
)

// Providers supplies the installed providers and their request budget.
type Providers interface {
	Started() <-chan struct{}
	Lookup(string) (repositorywire.ProviderInfo, bool)
	ForHost(string) (repositorywire.ProviderInfo, bool)
	ExtensionHost(string) (string, bool)
	CheckRemote(repositorywire.ProviderInfo, string) error
	Parse(context.Context, string, repositorywire.ProviderInfo) (repositorywire.Parsed, error)
	Link(context.Context, repositorywire.ProviderInfo, repositorywire.Identity, repositorywire.LinkInput) (repositorywire.TaskLink, error)
	DescribeTitle(context.Context, string, string) string
	WithBudget(context.Context, bool) context.Context
	Call(context.Context) (context.Context, context.CancelFunc)
	Unavailable(code, provider, name string) error
	FailureCode(error) (string, bool)
}

type Dependencies struct {
	Store           func() Store
	Legacy          func() LegacyStore
	Details         func() DetailsStore
	Catalog         func(context.Context) (repositorywire.Catalog, error)
	LegacyAddresses func(context.Context, string) ([]string, error)
	Providers       Providers
	Manager         func() string
	Changed         func(context.Context)
	Now             func() time.Time
	Log             func(string, ...any)
}

type Domain struct {
	store           func() Store
	legacy          func() LegacyStore
	details         func() DetailsStore
	catalog         func(context.Context) (repositorywire.Catalog, error)
	legacyAddresses func(context.Context, string) ([]string, error)
	providers       Providers
	manager         func() string
	changed         func(context.Context)
	now             func() time.Time
	log             func(string, ...any)
	reportedLinks   reportedLinkBook
}

func New(d Dependencies) *Domain {
	return &Domain{
		store: d.Store, legacy: d.Legacy, details: d.Details,
		catalog: d.Catalog, legacyAddresses: d.LegacyAddresses, providers: d.Providers,
		manager: d.Manager, changed: d.Changed, now: d.Now, log: d.Log,
	}
}
