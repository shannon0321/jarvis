package repolinks

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

// A to-do's links to an extension provider's repositories are resolved here, before the store's transaction and
// outside todos.writing: a link the to-do already has comes from storage (no call, so it is kept while the provider
// is off or gone), a new one from the provider (repo.link, and repo.describe for a missing title). Built-in links never
// reach a provider, and only a plain link on the provider's own hosts is sent to it (linkShape). Agents' reports never
// wait on a provider: the links it must be asked about are resolved off the hub's event loops (askReportedLater).
// Reads only say how the provider is now (describeProviderRow), without asking it anything.

// describeProviderRow sets an extension row's provider state and link labels for a read (never stored).
func (d *Domain) describeProviderRow(row *repositorywire.TaskRepository) {
	provider := row.SourceSnapshot.Identity.Provider
	if !repositorywire.IsExtensionProvider(provider) {
		return
	}
	info, ok := d.providers.Lookup(provider)
	switch {
	case !ok && !d.ProvidersListed():
		row.ProviderState = providerOff // not running yet, right after a restart
	case !ok:
		row.ProviderState = providerMissing
	case info.State == providerAvailable:
		row.ProviderState = providerAvailable
	default:
		row.ProviderState = providerOff
	}
	if ok && len(info.LinkKinds) > 0 {
		row.LinkKinds = slices.Clone(info.LinkKinds)
	}
}

// ProvidersListed: the extensions' manager lists its providers (it has started). Until then it lists none, and an
// address on a host no built-in owns could be any provider'd.
func (d *Domain) ProvidersListed() bool {
	started := d.providers.Started()
	select {
	case <-started:
		return true
	default:
		return started == nil
	}
}

// awaitProviders waits, while ctx lasts, for the providers to be listed.
func (d *Domain) AwaitProviders(ctx context.Context) {
	if started := d.providers.Started(); started != nil {
		select {
		case <-started:
		case <-ctx.Done():
		}
	}
}

// linkSources are what a to-do's link addresses are matched against, each read once when first needed: its saved
// repositories and the saved catalog (none when they can't be read; the store's own transaction then answers).
type linkSources struct {
	rows    func() []repositorywire.TaskRepository
	catalog func() []repositorywire.CatalogEntry
}

func (d *Domain) linkSources(ctx context.Context, id string) linkSources {
	return linkSources{
		rows: sync.OnceValue(func() []repositorywire.TaskRepository {
			if st := d.store(); st != nil {
				if set, err := st.TodoRepositories(ctx, id); err == nil {
					return set.Repositories
				}
			}
			return nil
		}),
		catalog: sync.OnceValue(func() []repositorywire.CatalogEntry {
			if catalog, err := d.catalog(ctx); err == nil {
				return catalog.Repositories
			}
			return nil
		}),
	}
}

// hasLinks: some input replaces a repository's links with at least one.
func hasLinks(inputs []repositorywire.TaskInput) bool {
	return slices.ContainsFunc(inputs, func(in repositorywire.TaskInput) bool { return len(in.Links) > 0 })
}

// resolveSetInput fills the links of a set request (PUT /todos/{id}/repositories). When the
// revisions it names are no longer current the store refuses it anyway, so nothing is asked.
func (d *Domain) resolveSetInput(ctx context.Context, id string, in repositorywire.SetInput) error {
	if !hasLinks(in.Repositories) || !repositorywire.ValidRevision(in.ExpectedRevision) || !repositorywire.ValidRevision(in.ExpectedCatalogRevision) ||
		len(in.Repositories) > repositorywire.MaxTaskRepositories {
		return nil
	}
	st := d.store()
	if st == nil {
		return nil
	}
	cur, err := st.TodoRepositories(ctx, id)
	if err != nil || cur.Revision != *in.ExpectedRevision {
		return nil
	}
	catalog := func() *repositorywire.Catalog {
		c, err := d.catalog(ctx)
		if err != nil || c.Revision != *in.ExpectedCatalogRevision {
			return nil
		}
		return &c
	}
	return d.resolveTaskInputs(ctx, cur.Repositories, catalog, in.Repositories)
}

// resolveCreateBindings fills the links of a new to-do's repositories (POST /todos).
func (d *Domain) ResolveCreateBindings(ctx context.Context, b *repositorywire.CreateBindings) error {
	if b == nil || !hasLinks(b.Repositories) || len(b.Repositories) > repositorywire.MaxTaskRepositories {
		return nil
	}
	catalog := func() *repositorywire.Catalog {
		c, err := d.catalog(ctx)
		if err != nil || c.Revision != *b.CatalogRevision {
			return nil
		}
		return &c
	}
	return d.resolveTaskInputs(ctx, nil, catalog, b.Repositories)
}

// resolveTaskInputs fills the links of every input on an extension provider's repository: rows are the saved ones,
// catalog (read only when a new repository has links) the saved catalog for the others.
func (d *Domain) resolveTaskInputs(ctx context.Context, rows []repositorywire.TaskRepository, catalog func() *repositorywire.Catalog, inputs []repositorywire.TaskInput) error {
	ctx = d.providers.WithBudget(ctx, false)
	var saved *repositorywire.Catalog
	read := false
	for _, in := range inputs {
		if len(in.Links) == 0 || len(in.Links) > repositorywire.MaxRepositoryLinks {
			continue
		}
		var source repositorywire.SourceSnapshot
		var stored []repositorywire.TaskLink
		if i := slices.IndexFunc(rows, func(r repositorywire.TaskRepository) bool { return r.RepoID == in.RepoID }); i >= 0 {
			source, stored = rows[i].SourceSnapshot, rows[i].Links
		} else {
			if !read && catalog != nil {
				saved, read = catalog(), true
			}
			if saved == nil {
				continue
			}
			i := slices.IndexFunc(saved.Repositories, func(e repositorywire.CatalogEntry) bool { return e.ID == in.RepoID })
			if i < 0 {
				continue
			}
			entry := saved.Repositories[i]
			source = repositorywire.SourceSnapshot{Identity: entry.Identity, ProviderName: entry.ProviderName}
		}
		if !repositorywire.IsExtensionProvider(source.Identity.Provider) {
			continue
		}
		for j := range in.Links {
			if err := d.resolveRowLink(ctx, source, stored, &in.Links[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolveRowLink fills one link of an extension repository: the saved link it names (by kind and number, or by its
// address), else the provider's answer. An input that is neither is left for the store to refuse.
func (d *Domain) resolveRowLink(ctx context.Context, source repositorywire.SourceSnapshot, stored []repositorywire.TaskLink, in *repositorywire.LinkInput) error {
	if in.URL != "" && (in.Kind != "" || in.Number != "") || in.URL == "" && (in.Kind != "issue" && in.Kind != "pull_request" || in.Number == "") {
		return nil
	}
	if i := slices.IndexFunc(stored, func(l repositorywire.TaskLink) bool {
		return in.URL != "" && l.CanonicalURL == in.URL || in.URL == "" && l.Kind == in.Kind && l.Number == in.Number
	}); i >= 0 {
		in.Resolved = &repositorywire.ResolvedLink{Source: source, Link: stored[i]}
		return nil
	}
	link, err := d.providerLink(ctx, source, stored, *in, "")
	if err != nil {
		return err
	}
	in.Resolved = &repositorywire.ResolvedLink{Source: source, Link: link}
	return nil
}

// linkShape: a link input as the built-ins take one, the only kind a provider is sent: a kind and a number (1 to 20
// digits, no leading zero), or an http(s) address with nothing but a path (no credentials, query or fragment).
func linkShape(in repositorywire.LinkInput) error {
	if in.URL == "" {
		n := in.Number
		if in.Kind != "issue" && in.Kind != "pull_request" || n == "" || len(n) > 20 || n[0] == '0' || strings.Trim(n, "0123456789") != "" {
			return repositorywire.Problem("invalid")
		}
		return nil
	}
	u, err := url.Parse(in.URL)
	if err != nil || len(in.URL) > 2048 || u.Scheme != "http" && u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Host == "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return repositorywire.Problem("link_repository_mismatch")
	}
	return nil
}

// providerLink asks source's provider for a link (repo.link), and for its title (repo.describe) when neither the
// caller nor the answer gave one, the repository does not have the link yet and it is of the kind wanted (only; ""
// any). A failed describe only means no title. A link that is not plain, or not on the provider's hosts, is refused
// without asking.
func (d *Domain) providerLink(ctx context.Context, source repositorywire.SourceSnapshot, stored []repositorywire.TaskLink, in repositorywire.LinkInput, only string) (repositorywire.TaskLink, error) {
	if err := linkShape(in); err != nil {
		return repositorywire.TaskLink{}, err
	}
	provider := source.Identity.Provider
	call, cancel := d.providers.Call(ctx)
	defer cancel()
	d.AwaitProviders(call)
	info, ok := d.providers.Lookup(provider)
	switch {
	case !ok && !d.ProvidersListed():
		return repositorywire.TaskLink{}, d.providers.Unavailable("providers_starting", provider, source.ProviderName)
	case !ok:
		return repositorywire.TaskLink{}, d.providers.Unavailable("no_provider", provider, source.ProviderName)
	case info.State != providerAvailable:
		return repositorywire.TaskLink{}, d.providers.Unavailable("provider_off", provider, cmp.Or(info.Name, source.ProviderName))
	case in.URL != "" && d.providers.CheckRemote(info, in.URL) != nil:
		return repositorywire.TaskLink{}, repositorywire.Problem("link_repository_mismatch")
	}
	link, err := d.providers.Link(call, info, source.Identity, repositorywire.LinkInput{URL: in.URL, Kind: in.Kind, Number: in.Number})
	if err != nil {
		return repositorywire.TaskLink{}, err
	}
	known := slices.ContainsFunc(stored, func(l repositorywire.TaskLink) bool { return l.Kind == link.Kind && l.Number == link.Number })
	if strings.TrimSpace(in.Title) == "" && link.Title == "" && !known && (only == "" || link.Kind == only) {
		link.Title = d.providers.DescribeTitle(call, info.ID, link.CanonicalURL)
	}
	return link, nil
}

// linkRoute is who answers for a URL-only link.
type linkRoute int

const (
	routeBuiltin  linkRoute = iota // the built-in rules, offline
	routeSaved                     // a link the to-do saved on an extension repository (in.Resolved is set)
	routeProvider                  // the provider claiming the address's host, to be asked
	routeUnknown                   // the providers are not listed yet: no one can tell
)

// routeLinkURL says who answers for a URL-only link (reports, stages, legacy links),
// asking no one. A saved extension link with that address comes from storage. An address the built-in rules give a
// GitHub or GitLab repository the to-do or the catalog already has stays with those rules: that choice was explicit,
// on any host. Otherwise a host an installed provider claims is its own; a host only saved extension repositories use
// (the to-do's or the catalog's) is no_provider, never a built-in guess; anything else keeps the built-in rules.
func (d *Domain) routeLinkURL(src linkSources, in *repositorywire.LinkInput) (repositorywire.ProviderInfo, linkRoute, error) {
	var info repositorywire.ProviderInfo
	if in.Kind != "" || in.Number != "" || in.Resolved != nil {
		return info, routeBuiltin, nil
	}
	host, ok := d.providers.ExtensionHost(in.URL)
	if !ok {
		return info, routeBuiltin, nil
	}
	for _, row := range src.rows() {
		if !repositorywire.IsExtensionProvider(row.SourceSnapshot.Identity.Provider) {
			continue
		}
		if i := slices.IndexFunc(row.Links, func(l repositorywire.TaskLink) bool { return l.CanonicalURL == in.URL }); i >= 0 {
			in.Resolved = &repositorywire.ResolvedLink{Source: row.SourceSnapshot, Link: row.Links[i]}
			return info, routeSaved, nil
		}
	}
	route, err := routeUnknown, error(nil)
	if d.ProvidersListed() {
		if info, route, err = d.hostRoute(src, host); route == routeBuiltin && err == nil {
			return info, route, nil
		}
	}
	if guess, _, gerr := repositorywire.ParseTaskLink(in.URL); gerr == nil &&
		(slices.ContainsFunc(src.rows(), func(r repositorywire.TaskRepository) bool { return r.SourceSnapshot.Identity == guess }) ||
			slices.ContainsFunc(src.catalog(), func(e repositorywire.CatalogEntry) bool { return e.Identity == guess })) {
		return repositorywire.ProviderInfo{}, routeBuiltin, nil
	}
	return info, route, err
}

// hostRoute is who answers for an address on host (no built-in's): the installed provider claiming it, else
// no_provider when saved extension repositories use it, else the built-in rules.
func (d *Domain) hostRoute(src linkSources, host string) (repositorywire.ProviderInfo, linkRoute, error) {
	if info, ok := d.providers.ForHost(host); ok {
		return info, routeProvider, nil
	}
	for _, row := range src.rows() {
		if id := row.SourceSnapshot.Identity; repositorywire.IsExtensionProvider(id.Provider) && d.identityHost(id) == host {
			return repositorywire.ProviderInfo{}, routeBuiltin, d.providers.Unavailable("no_provider", id.Provider, row.SourceSnapshot.ProviderName)
		}
	}
	for _, entry := range src.catalog() {
		if repositorywire.IsExtensionProvider(entry.Provider) && d.identityHost(entry.Identity) == host {
			return repositorywire.ProviderInfo{}, routeBuiltin, d.providers.Unavailable("no_provider", entry.Provider, entry.ProviderName)
		}
	}
	return repositorywire.ProviderInfo{}, routeBuiltin, nil
}

// resolveLinkURL fills a URL-only link that belongs to an extension provider (routeLinkURL), asking it when it must
// (repo.parse, then repo.link); right after a restart it first waits, within ctx's budget, for the providers to be
// listed. handled is false for a link the built-in rules take, offline. only is the kind the caller keeps ("" any).
func (d *Domain) resolveLinkURL(ctx context.Context, src linkSources, in *repositorywire.LinkInput, only string) (handled bool, err error) {
	ctx = d.providers.WithBudget(ctx, false)
	info, route, err := d.routeLinkURL(src, in)
	if route == routeUnknown {
		wait, cancel := d.providers.Call(ctx)
		d.AwaitProviders(wait)
		cancel()
		info, route, err = d.routeLinkURL(src, in)
	}
	switch {
	case err != nil:
		return true, err
	case route == routeUnknown:
		host, _ := d.providers.ExtensionHost(in.URL)
		return true, d.providers.Unavailable("providers_starting", "", host)
	case route == routeProvider:
		return true, d.resolveProviderURL(ctx, info, src, in, only)
	}
	return route == routeSaved, nil
}

// resolveProviderURL asks the provider claiming in.URL's host which repository and link it is. A repository the to-do
// or the catalog saved under an earlier id of the provider's extension keeps the identity it was saved with, so the
// store finds it (sameRepository).
func (d *Domain) resolveProviderURL(ctx context.Context, info repositorywire.ProviderInfo, src linkSources, in *repositorywire.LinkInput, only string) error {
	if err := linkShape(*in); err != nil {
		return err
	}
	if info.State != providerAvailable {
		return d.providers.Unavailable("provider_off", info.ID, info.Name)
	}
	ctx = d.providers.WithBudget(ctx, false)
	call, cancel := d.providers.Call(ctx)
	parsed, err := d.providers.Parse(call, in.URL, info)
	cancel()
	if errors.Is(err, repositorywire.ErrRemote) {
		return repositorywire.Problem("invalid")
	}
	if err != nil {
		return err
	}
	source := repositorywire.SourceSnapshot{Identity: parsed.Identity, CloneURL: parsed.Identity.CanonicalURL, TransportOrigin: "canonical_default",
		ProviderName: parsed.ProviderName}
	if parsed.CloneURL != "" {
		source.CloneURL, source.TransportOrigin = parsed.CloneURL, "provider"
	}
	var stored []repositorywire.TaskLink
	if i := slices.IndexFunc(src.rows(), func(row repositorywire.TaskRepository) bool {
		return d.SameRepository(row.SourceSnapshot.Identity, parsed.Identity)
	}); i >= 0 {
		row := src.rows()[i]
		source, stored = row.SourceSnapshot, row.Links
	} else {
		saved := make([]repositorywire.Identity, 0, len(src.catalog()))
		for _, entry := range src.catalog() {
			saved = append(saved, entry.Identity)
		}
		source.Identity = d.StoredIdentity(parsed.Identity, saved)
	}
	link, err := d.providerLink(ctx, source, stored, *in, only)
	if err != nil {
		return err
	}
	in.Resolved = &repositorywire.ResolvedLink{Source: source, Link: link}
	return nil
}

// sameRepository: a and b are one repository, also when a was saved under an extension's earlier id.
func (d *Domain) SameRepository(a, b repositorywire.Identity) bool {
	if a == b {
		return true
	}
	return a.InstanceURL == b.InstanceURL && a.Path == b.Path && a.CanonicalURL == b.CanonicalURL && d.sameProvider(a.Provider, b.Provider)
}

// sameProvider: a and b are one provider, also when one is an earlier id of its extension (after a market rename both
// resolve to its current id). A lookup, never a call.
func (d *Domain) sameProvider(a, b string) bool {
	if a == b {
		return true
	}
	if !repositorywire.IsExtensionProvider(a) || !repositorywire.IsExtensionProvider(b) {
		return false
	}
	pa, ok := d.providers.Lookup(a)
	pb, ok2 := d.providers.Lookup(b)
	return ok && ok2 && pa.ID == pb.ID
}

// storedIdentity is identity as it was saved: itself when saved has it, else the first of saved that is the same
// repository under an earlier id of its extension. Stored identities are compared exactly (the store's transactions
// call nothing), so a provider's answer under its extension's current id takes the stored one first.
func (d *Domain) StoredIdentity(identity repositorywire.Identity, saved []repositorywire.Identity) repositorywire.Identity {
	if !repositorywire.IsExtensionProvider(identity.Provider) || slices.Contains(saved, identity) {
		return identity
	}
	for _, id := range saved {
		if d.SameRepository(id, identity) {
			return id
		}
	}
	return identity
}

// identityHost is the lowercase host of a repository's instance.
func (d *Domain) identityHost(id repositorywire.Identity) string {
	host, _ := d.providers.ExtensionHost(id.InstanceURL)
	return host
}

// claimedHost: raw is on a host an installed extension provider claims, on or off. No call.
func (d *Domain) claimedHost(raw string) bool {
	host, ok := d.providers.ExtensionHost(raw)
	if !ok {
		return false
	}
	_, ok = d.providers.ForHost(host)
	return ok
}
