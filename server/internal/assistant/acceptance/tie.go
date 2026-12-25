package acceptance

import (
	"net/url"
	"slices"
	"time"
)

// Ran records the review round, criteria and checks observed by an HTTP run.
type Ran struct {
	Pending  bool
	Since    time.Time
	DoneWhen []string
	Checks   []Check
}

// Same says o is r still.
func (r Ran) Same(o Ran) bool {
	return r.Pending == o.Pending && r.Since.Equal(o.Since) && slices.Equal(r.DoneWhen, o.DoneWhen) && slices.Equal(r.Checks, o.Checks)
}

// Place is raw as evidence names it: scheme, host and path, never the query, a fragment or credentials.
func Place(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(an address)"
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}
