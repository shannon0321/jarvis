package todoread

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// MaxLimit is the most to-dos one todo_list page holds, and pageBytes what their lines take at most: a runtime shows
// only the start and the end of a tool result above about 10 KB, and a list says nothing of a middle that is gone.
const (
	MaxLimit  = 200
	pageBytes = 9_000
)

// The orders todo_list knows: SortDefault is open before done, the latest pins first, then the newest made; the
// others are newest first by that time. SortDone puts a to-do that is not done after every done one.
const (
	SortDefault = "default"
	SortUpdated = "updated"
	SortCreated = "created"
	SortDone    = "done"
)

type List struct {
	Status       string `json:"status"`
	WithAgents   *bool  `json:"with_agents"`
	Pinned       *bool  `json:"pinned"`
	Query        string `json:"query"`
	Project      string `json:"project"`
	Kind         string `json:"kind"`
	Limit        int    `json:"limit"`
	IncludeNotes bool   `json:"include_notes"`
	// Since and Until bound the time Sort names (updated when Sort is the default): RFC 3339, a day 2006-01-02 (whole:
	// since its start, until its end), "2006-01-02 15:04" in the owner's zone, or how long ago (30m, 24h, 7d, 2w).
	Since string `json:"since"`
	Until string `json:"until"`
	// ExcludeProject leaves out the to-dos of one project label or of a list of them.
	ExcludeProject json.RawMessage `json:"exclude_project"`
	// HasRepos: true keeps the to-dos linked to a repository or a pull request, false those linked to neither.
	HasRepos *bool `json:"has_repos"`
	// NeedsOwner: true keeps the to-dos waiting on the owner (NeedsOwner says why), false the others.
	NeedsOwner *bool  `json:"needs_owner"`
	Sort       string `json:"sort"`
	// Cursor is where a page starts, as the previous page's footer gave it.
	Cursor string `json:"cursor"`

	// Read off the arguments by DecodeList: the excluded labels, the time window (zero: unbounded on that side) and
	// the page's first position.
	Exclude  []string  `json:"-"`
	From, To time.Time `json:"-"`
	Offset   int       `json:"-"`
}

// DecodeList reads todo_list's arguments. now and loc read since and until: loc is the owner's time zone.
func DecodeList(args json.RawMessage, now time.Time, loc *time.Location) (a List, err error) {
	if err := json.Unmarshal(args, &a); err != nil {
		return a, fmt.Errorf("arguments: %w", err)
	}
	status := cmp.Or(strings.ToLower(strings.TrimSpace(a.Status)), "open")
	if status != "open" && status != "done" && status != "all" {
		return a, fmt.Errorf("status must be open, done or all, not %q", a.Status)
	}
	if a.Limit <= 0 {
		a.Limit = 50
	}
	a.Limit = min(a.Limit, MaxLimit)

	kind := strings.ToLower(strings.TrimSpace(a.Kind))
	if kind != "" && kind != "todo" && kind != managerstore.KindConcern {
		return a, fmt.Errorf("kind must be todo or concern, not %q", a.Kind)
	}
	q := strings.ToLower(strings.TrimSpace(a.Query))
	a.Status, a.Kind, a.Query = status, kind, q

	a.Sort = cmp.Or(strings.ToLower(strings.TrimSpace(a.Sort)), SortDefault)
	if !slices.Contains([]string{SortDefault, SortUpdated, SortCreated, SortDone}, a.Sort) {
		return a, fmt.Errorf("sort must be default, updated, created or done, not %q", a.Sort)
	}
	if a.Exclude, err = projectList(a.ExcludeProject); err != nil {
		return a, err
	}
	if a.From, err = boundOf("since", a.Since, now, loc, false); err != nil {
		return a, err
	}
	if a.To, err = boundOf("until", a.Until, now, loc, true); err != nil {
		return a, err
	}
	if !a.From.IsZero() && !a.To.IsZero() && !a.From.Before(a.To) {
		return a, fmt.Errorf("since (%s) must be before until (%s)", a.From.In(loc).Format(time.RFC3339), a.To.In(loc).Format(time.RFC3339))
	}
	if a.Offset, err = readCursor(a.Cursor); err != nil {
		return a, err
	}
	return a, nil
}

// projectList reads exclude_project: one label or a list of labels, trimmed, each once.
func projectList(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var list []string
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		list = []string{one}
	} else if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("exclude_project must be a project label or a list of them")
	}
	var out []string
	for _, p := range list {
		if p = strings.TrimSpace(p); p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// cursorPrefix starts every cursor todo_list hands out, so a cursor is never mistaken for a limit.
const cursorPrefix = "o"

func cursorAt(offset int) string { return cursorPrefix + strconv.Itoa(offset) }

func readCursor(c string) (int, error) {
	c = strings.TrimSpace(c)
	if c == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimPrefix(c, cursorPrefix))
	if !strings.HasPrefix(c, cursorPrefix) || err != nil || n < 0 {
		return 0, fmt.Errorf("cursor %q is not one a todo_list page gave; leave it out for the first page", c)
	}
	return n, nil
}

// RenderPage writes page, the to-dos from a.Offset of the total that matched, one line each (with a note excerpt when
// asked for), as many as pageBytes holds, and how to read the next page when more matched.
func RenderPage[T any](a List, page []T, total int, loc *time.Location, line, notes func(T) string) (string, error) {
	var b, lines strings.Builder
	shown := 0
	for _, t := range page {
		entry := "- " + line(t) + "\n"
		if a.IncludeNotes {
			if n := textfmt.OneLine(notes(t)); n != "" {
				entry += "  notes: " + textfmt.Clip(n, 160) + "\n"
			}
		}
		if shown > 0 && lines.Len()+len(entry) > pageBytes {
			break
		}
		lines.WriteString(entry)
		shown++
	}
	switch {
	case total == 0:
		return "No to-dos match.", nil
	case len(page) == 0:
		return fmt.Sprintf("No to-dos from position %d: %d match; leave cursor out for the first page.", a.Offset, total), nil
	case a.Offset > 0:
		fmt.Fprintf(&b, "%d to-do(s), %d–%d shown, times in %s:\n", total, a.Offset+1, a.Offset+shown, loc)
	default:
		fmt.Fprintf(&b, "%d to-do(s), times in %s:\n", total, loc)
	}
	b.WriteString(lines.String())
	if rest := total - a.Offset - shown; rest > 0 {
		raise := ""
		if shown == len(page) { // the limit ended the page, not its size
			raise = fmt.Sprintf(" raise limit (at most %d),", MaxLimit)
		}
		fmt.Fprintf(&b, "… and %d more: filter,%s or pass cursor=%q for the next page.\n", rest, raise, cursorAt(a.Offset+shown))
	}
	return b.String(), nil
}

func (a List) MatchesMetadata(project, filter string, done, pinned, concern bool) bool {
	if a.Status == "open" && done || a.Status == "done" && !done {
		return false
	}
	if a.Pinned != nil && *a.Pinned != pinned {
		return false
	}
	if filter != "" && project != filter || a.Kind == managerstore.KindConcern && !concern || a.Kind == "todo" && concern {
		return false
	}
	return !slices.Contains(a.Exclude, project)
}
