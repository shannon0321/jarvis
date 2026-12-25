package repolinks

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

type LegacyStore interface {
	ImportTodoRepositoryLinks(context.Context, string, []string, string) (repositorywire.TaskSet, bool, error)
}

type DetailsStore interface {
	ImportTodoRepositoryLinkDetails(context.Context, string, []repositorywire.LinkInput, string) (repositorywire.TaskSet, bool, error)
}

// knownTodoLinks are the links a to-do kept before repository associations, read offline, with the addresses they
// were found as.
func knownTodoLinks(addresses []string) (raws, urls []string) {
	for _, raw := range addresses {
		if _, link, err := repositorywire.ParseTaskLink(raw); err == nil {
			raws, urls = append(raws, raw), append(urls, link.CanonicalURL)
		}
	}
	return raws, urls
}

func (d *Domain) importTodoRepositoryLinks(ctx context.Context, id string, urls []string, source string) error {
	st := d.legacy()
	if st == nil {
		return nil
	} // Older/in-memory adapters retain their existing task behavior.
	_, changed, err := st.ImportTodoRepositoryLinks(ctx, id, urls, source)
	if err == nil && changed {
		d.changed(ctx)
	}
	return err
}

func (d *Domain) importLegacyTodoRepositoryLinks(ctx context.Context, id string) error {
	if d.legacy() == nil {
		return nil
	}
	addresses, err := d.legacyAddresses(ctx, id)
	if err != nil {
		return err
	}
	// This runs on every read: it never asks a provider and leaves the links one answers for alone. Until the providers
	// are listed (right after a restart) it waits for a later read, so their hosts never get the built-in guess.
	raws, known := knownTodoLinks(addresses)
	src, urls := d.linkSources(ctx, id), []string{}
	for i, raw := range raws {
		in := repositorywire.LinkInput{URL: raw}
		_, route, err := d.routeLinkURL(src, &in)
		if route == routeUnknown {
			return nil
		}
		if err == nil && route == routeBuiltin {
			urls = append(urls, known[i])
		}
	}
	return d.importTodoRepositoryLinks(ctx, id, urls, "legacy")
}
