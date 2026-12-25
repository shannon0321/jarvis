package repolinks

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

// ImportReportedLinks records the links an agent reported (only: the one kind kept, "" for any): built-in and saved
// ones now, offline as before; the ones a provider must be asked about later, off the hub's event loops
// (askReportedLater). A link whose provider is off or gone is skipped and logged. Reported roles (delivery/reference)
// ride along on each link; an absent role keeps the delivery default.
func (d *Domain) ImportReportedLinks(ctx context.Context, id string, raws []string, only string, roles map[string]string) error {
	src := d.linkSources(ctx, id)
	var links []repositorywire.LinkInput
	var later []string
	for _, raw := range raws {
		in, ask, err := d.reportedLink(src, raw, only)
		switch {
		case err != nil:
			d.log("task %s: repository link skipped: %v", id, err)
		case ask:
			later = append(later, raw)
		case in != nil:
			if role := roles[raw]; role != "" {
				in.Role = role
			}
			links = append(links, *in)
		}
	}
	d.askReportedLater(ctx, id, later, only, roles)
	return d.importReported(ctx, id, links)
}

// reportedLink is a reported address as a link to record now (nil: none), or ask when its provider must be asked
// first, or the providers are not listed yet. It asks no one.
func (d *Domain) reportedLink(src linkSources, raw, only string) (*repositorywire.LinkInput, bool, error) {
	_, link, err := repositorywire.ParseTaskLink(raw)
	if err != nil && d.ProvidersListed() && !d.claimedHost(raw) {
		return nil, false, nil // not a link of any provider's
	}
	in := repositorywire.LinkInput{URL: raw}
	info, route, rerr := d.routeLinkURL(src, &in)
	switch {
	case rerr != nil:
		return nil, false, rerr
	case route == routeUnknown:
		return nil, true, nil
	case route == routeProvider && info.State != providerAvailable:
		return nil, false, d.providers.Unavailable("provider_off", info.ID, info.Name)
	case route == routeProvider:
		return nil, linkShape(in) == nil, nil // an address with a query or a fragment is no link
	case route == routeSaved:
		return keptLink(in, only), false, nil
	}
	if err != nil || only != "" && link.Kind != only {
		return nil, false, nil
	}
	return &repositorywire.LinkInput{URL: link.CanonicalURL}, false, nil
}

// keptLink is a resolved link as recorded, when it is of the kind kept (only; "" any).
func keptLink(in repositorywire.LinkInput, only string) *repositorywire.LinkInput {
	if only != "" && in.Resolved.Link.Kind != only {
		return nil
	}
	in.URL = in.Resolved.Link.CanonicalURL
	return &in
}

// reportedLinkBook keeps the reported addresses a provider is asked about off the hub's event loops. An address of a
// to-do is asked about by one resolution at a time, and once its provider answered (it is saved, or the provider has
// no link of the kind kept, needs a sign-in or refused), not again for reportedLinkRetry: only a reply that names it
// after that asks again. A call that got no answer leaves it to the next reply that names it (providerAnswered).
type reportedLinkBook struct {
	mu     sync.Mutex
	until  map[string]time.Time // to-do id and address → when it may be asked about again
	asking map[string]bool      // to-do id and address → a resolution is asking about it now
}

// reportedLinkRetry is how long a reported address its provider answered is not asked about again.
const reportedLinkRetry = 5 * time.Minute

// askReportedLater resolves reported addresses through their provider in the background, so the hub's events (and a
// restart's replay of every task session's last reply) never wait on an extension, and one reply asks about an
// address once, its PR included. Each address has a provider budget of its own, so a slow answer about one never
// leaves the next without time.
func (d *Domain) askReportedLater(ctx context.Context, id string, raws []string, only string, roles map[string]string) {
	if len(raws) == 0 {
		return
	}
	b := &d.reportedLinks
	now := d.now()
	b.mu.Lock()
	maps.DeleteFunc(b.until, func(_ string, until time.Time) bool { return now.After(until) })
	if b.until == nil {
		b.until = map[string]time.Time{}
	}
	if b.asking == nil {
		b.asking = map[string]bool{}
	}
	ask := []string{}
	for _, raw := range raws {
		if key := id + " " + raw; b.until[key].IsZero() && !b.asking[key] {
			b.asking[key] = true
			ask = append(ask, raw)
		}
	}
	b.mu.Unlock()
	if len(ask) == 0 {
		return
	}
	go func() {
		ctx := context.WithoutCancel(ctx)
		wait, cancel := context.WithTimeout(ctx, time.Minute)
		d.AwaitProviders(wait)
		cancel()
		src := d.linkSources(ctx, id)
		var links []repositorywire.LinkInput
		answered := []string{}
		for _, raw := range ask {
			in := repositorywire.LinkInput{URL: raw}
			budget := d.providers.WithBudget(ctx, true)
			handled, err := d.resolveLinkURL(budget, src, &in, only)
			if d.providerAnswered(err) {
				answered = append(answered, raw)
			}
			switch {
			case err != nil:
				d.log("task %s: repository link skipped: %v", id, err)
			case handled:
				if kept := keptLink(in, only); kept != nil {
					if role := roles[raw]; role != "" {
						kept.Role = role
					}
					links = append(links, *kept)
				}
			default:
				if _, link, err := repositorywire.ParseTaskLink(raw); err == nil && (only == "" || link.Kind == only) {
					links = append(links, repositorywire.LinkInput{URL: link.CanonicalURL, Role: roles[raw]})
				}
			}
		}
		if err := d.importReported(ctx, id, links); err != nil {
			d.log("task %s: repository links not saved: %v", id, err)
			answered = nil // not saved: the next reply that names them tries again
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, raw := range ask {
			delete(b.asking, id+" "+raw)
		}
		for _, raw := range answered {
			b.until[id+" "+raw] = d.now().Add(reportedLinkRetry)
		}
	}()
}

// providerAnswered: err (nil included) is an answer about a reported address: it was placed, or its provider said it
// has no such link, needs a sign-in or refused. A call that got no answer (out of time, canceled, or failed, which is
// also how a call that timed out reads), a provider that is off or missing, and the providers still starting are not.
func (d *Domain) providerAnswered(err error) bool {
	code, ok := d.providers.FailureCode(err)
	if !ok {
		return true
	}
	return code == "not_found" || code == "not_signed_in" || code == "refused"
}

// importReported records reported links: by address alone when no provider resolved any and no link carries a role,
// as before. A role needs the details path so it survives into the stored TaskLink.
func (d *Domain) importReported(ctx context.Context, id string, links []repositorywire.LinkInput) error {
	hasDetails := slices.ContainsFunc(links, func(in repositorywire.LinkInput) bool { return in.Resolved != nil || in.Role != "" })
	if !hasDetails {
		urls := make([]string, 0, len(links))
		for _, in := range links {
			urls = append(urls, in.URL)
		}
		if len(urls) == 0 {
			return nil
		}
		return d.importTodoRepositoryLinks(ctx, id, urls, "report")
	}
	return d.importTodoRepositoryLinkDetails(ctx, id, links, "report")
}

// importTodoRepositoryLinkDetails is importTodoRepositoryLinks for links with titles or resolved by their provider.
func (d *Domain) importTodoRepositoryLinkDetails(ctx context.Context, id string, links []repositorywire.LinkInput, source string) error {
	st := d.details()
	if st == nil {
		return repositorywire.Problem("store_unavailable")
	}
	_, changed, err := st.ImportTodoRepositoryLinkDetails(ctx, id, links, source)
	if err == nil && changed {
		d.changed(ctx)
	}
	return err
}
