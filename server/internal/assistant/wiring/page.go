package wiring

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

const (
	// onePage is how many rows stand on one page; a longer collection goes in pages of pageSize.
	onePage  = 12
	pageSize = 10
)

type pageQuery struct {
	Inactive    bool // the folded collection instead
	Page, Limit int
	Cursor      string
	Filters     []string // what was asked for, which a continuation must ask for again
}

type pageCursor struct {
	Filter string `json:"f"`
	After  string `json:"a"`
}

// sortKey is a row's place: exceptions first, then regular, then inactive, each by title and id.
func sortKey(r assistantwire.WiringRow) string {
	rank := "1"
	switch r.Partition {
	case assistantwire.WiringException:
		rank = "0"
	case assistantwire.WiringInactive:
		rank = "2"
	}
	first := "1"
	if r.ID == rowID(sourceRow, PersonaSource) {
		first = "0"
	}
	return strings.Join([]string{rank, first, strings.ToLower(r.Title), r.ID}, "\x00")
}

// paginate sorts rows into their partitions and cuts q's page: exceptions and the others share its allowance, so an
// overflow of exceptions goes on before the first regular row. The rows of the page come back as they are ordered.
func paginate(name string, rows []assistantwire.WiringRow, q pageQuery) ([]assistantwire.WiringRow, assistantwire.WiringList) {
	list := assistantwire.WiringList{Name: name, Page: 1, TotalPages: 1}
	slices.SortStableFunc(rows, func(a, b assistantwire.WiringRow) int { return cmp.Compare(sortKey(a), sortKey(b)) })
	var shown []assistantwire.WiringRow
	for _, r := range rows {
		list.Counts.Total++
		switch r.Partition {
		case assistantwire.WiringException:
			list.Counts.Exceptions++
		case assistantwire.WiringInactive:
			list.Counts.Inactive++
		default:
			list.Counts.Regular++
		}
		if (r.Partition == assistantwire.WiringInactive) == q.Inactive {
			shown = append(shown, r)
		}
	}
	limit := pageSize
	if len(shown) <= onePage {
		limit = onePage
	}
	if q.Limit > 0 && q.Limit < limit {
		limit = q.Limit
	}
	list.TotalPages = max(1, (len(shown)+limit-1)/limit)
	raw, _ := json.Marshal(append([]string{name}, q.Filters...))
	sum := sha256.Sum256(raw)
	filter := hex.EncodeToString(sum[:6])
	start := 0
	if q.Cursor != "" {
		c, ok := decodeCursor[pageCursor](q.Cursor)
		if !ok || c.Filter != filter {
			list.Reset = true
		} else {
			start = len(shown)
			for i, r := range shown {
				if sortKey(r) > c.After {
					start = i
					break
				}
			}
		}
		list.Page = min(list.TotalPages, start/limit+1)
	} else {
		list.Page = min(list.TotalPages, max(1, q.Page))
		start = (list.Page - 1) * limit
	}
	end := min(len(shown), start+limit)
	out := []assistantwire.WiringRow{}
	if start < end {
		out = shown[start:end]
	}
	if list.HasMore = end < len(shown); list.HasMore {
		list.NextCursor = encodeCursor(pageCursor{Filter: filter, After: sortKey(shown[end-1])})
	}
	return out, list
}

// split puts a page's rows in the list's two arrays.
func split(list *assistantwire.WiringList, rows []assistantwire.WiringRow) {
	for _, r := range rows {
		if r.Partition == assistantwire.WiringException {
			list.Exceptions = append(list.Exceptions, r)
		} else {
			list.Items = append(list.Items, r)
		}
	}
}
