package inbox

import (
	"context"
	"slices"
	"strings"
	"time"
)

// pushedSource is the source of the items a push brought in (external_items.go).
const pushedSource = "http"

// PushSource is what one pushing source (POST /api/v1/inbox/messages) has sent since a moment.
type PushSource struct {
	Name     string // what the source calls itself: self-reported
	Received int
	LastAt   time.Time
}

// PushSources are the sources whose pushes took something in since, by name, read from the items held.
func (d *Domain) PushSources(ctx context.Context, since time.Time) ([]PushSource, error) {
	if err := d.Ready(ctx); err != nil {
		return nil, err
	}
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	by := map[string]*PushSource{}
	for _, it := range b.items {
		if it.Source != pushedSource || it.MergedInto != "" || it.AccountName == "" || it.ArrivedAt.Before(since) {
			continue
		}
		s := by[it.AccountName]
		if s == nil {
			s = &PushSource{Name: it.AccountName}
			by[it.AccountName] = s
		}
		s.Received++
		if it.ArrivedAt.After(s.LastAt) {
			s.LastAt = it.ArrivedAt
		}
	}
	out := make([]PushSource, 0, len(by))
	for _, s := range by {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b PushSource) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
