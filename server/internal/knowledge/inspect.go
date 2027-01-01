package knowledge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type Filter struct {
	Domains     []string
	Projects    []string
	EntityTypes []string
	Roles       []string
	Excluded    []string
	Status      string
	Stale       bool
}

func (f Filter) accepts(p Page) bool {
	m := p.Metadata
	for _, choice := range []struct {
		set   []string
		value string
	}{
		{f.Domains, m.Domain}, {f.Projects, m.Project}, {f.EntityTypes, m.EntityType}, {f.Roles, m.Role},
	} {
		if len(choice.set) > 0 && !slices.Contains(choice.set, choice.value) {
			return false
		}
	}
	for _, name := range f.Excluded {
		if p.Path == name || strings.HasPrefix(p.Path, strings.TrimSuffix(name, "/")+"/") {
			return false
		}
	}
	return f.Status == "" || f.Status == m.Status
}

type Row struct {
	Path          string   `json:"path"`
	Title         string   `json:"title"`
	Domain        string   `json:"domain"`
	Project       string   `json:"project"`
	EntityType    string   `json:"entity_type"`
	Status        string   `json:"status"`
	LastConfirmed string   `json:"last_confirmed"`
	Summary       string   `json:"summary"`
	Flags         []string `json:"flags"`
}

func (e *Engine) List(ctx context.Context, filter Filter) ([]Row, error) {
	rows := []Row{}
	now := e.now()
	err := e.view(ctx, func(r repo) error {
		pages, err := e.corpus(ctx, r)
		if err != nil {
			return err
		}
		for _, p := range pages {
			m := p.Metadata
			if !strings.HasPrefix(p.Path, "knowledge/") &&
				!(isCache(p.Path) && slices.Contains(filter.EntityTypes, "feishu_doc")) {
				continue
			}
			if !filter.accepts(p) || filter.Stale && !freshness(p, now) {
				continue
			}
			rows = append(rows, Row{Path: p.Path, Title: m.Title, Domain: m.Domain, Project: m.Project,
				EntityType: m.EntityType, Status: m.Status, LastConfirmed: m.LastConfirmed, Summary: m.Summary, Flags: flags(p, now)})
		}
		return nil
	})
	slices.SortFunc(rows, func(a, b Row) int {
		return cmp.Or(cmp.Compare(a.EntityType, b.EntityType), cmp.Compare(a.Path, b.Path))
	})
	return rows, err
}

type Match struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type GrepOptions struct {
	Regex         bool
	CaseSensitive bool
	IncludeCache  bool
	CurrentOnly   bool
	Prefix        string
	Limit         int
	width         int // of a match's text
}

func (e *Engine) Grep(ctx context.Context, pattern string, opts GrepOptions) ([]Match, error) {
	opts.width = 220
	return e.matches(ctx, pattern, opts, "", Match{}, false)
}

// Scan pages through literal matches in Grep's order, by path and line: the ones after the match a
// caller has, so that a write in between neither repeats nor skips any other.
func (e *Engine) Scan(ctx context.Context, match, kind string, after Match, limit int) ([]Match, error) {
	return e.matches(ctx, match, GrepOptions{Limit: limit, width: 120}, kind, after, match == "*")
}

func (e *Engine) matches(ctx context.Context, pattern string, opts GrepOptions, kind string, after Match, list bool) ([]Match, error) {
	if pattern == "" || opts.Limit < 1 {
		return nil, errors.New("grep requires a pattern and a positive match limit")
	}
	// Masking a page takes far longer than looking through it, so a page without the text is left out
	// first. Its file does not tell when lines or the text of a mask decide.
	look := !opts.Regex && !strings.ContainsAny(pattern, "[]")
	if !opts.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !opts.CaseSensitive {
		pattern = "(?i)" + pattern
	}
	expression, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid search expression")
	}
	look = look && !expression.MatchString(maskTexts())
	hits := []Match{}
	err = e.view(ctx, func(r repo) error {
		pages, err := e.corpus(ctx, r)
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(r.Path)
		if err != nil {
			return fmt.Errorf("could not open knowledge checkout")
		}
		defer root.Close()
		for _, p := range pages {
			if err := ctx.Err(); err != nil {
				return err
			}
			if p.Path < after.Path || kind != "" && p.Metadata.EntityType != kind || !strings.HasPrefix(p.Path, opts.Prefix) ||
				!strings.HasPrefix(p.Path, "knowledge/") && !(opts.IncludeCache && isCache(p.Path)) ||
				opts.CurrentOnly && p.Metadata.Status != "current" {
				continue
			}
			if list {
				if p.Path == after.Path {
					continue
				}
				hits = append(hits, Match{Path: p.Path, Text: p.Metadata.Title})
				if len(hits) == opts.Limit {
					return nil
				}
				continue
			}
			raw, err := r.committed(ctx, p.Path, func() ([]byte, error) {
				raw, _, err := readManagedFile(root, p.Path)
				return raw, err
			})
			if err != nil {
				return err
			}
			if look && !expression.Match(raw) {
				continue
			}
			for i, line := range strings.Split(redact(string(raw), r.Path), "\n") {
				if p.Path == after.Path && i < after.Line {
					continue
				}
				if pos := expression.FindStringIndex(line); pos != nil {
					hits = append(hits, Match{p.Path, i + 1, snippet(line, pos[0], opts.width)})
					if len(hits) == opts.Limit {
						return nil
					}
				}
			}
		}
		return nil
	})
	return hits, err
}

func snippet(text string, offset, max int) string {
	if utf8.RuneCountInString(text) <= max {
		return strings.TrimSpace(text)
	}
	runes := []rune(text)
	start := min(len(runes)-max, utf8.RuneCountInString(text[:offset])-max/3)
	if start < 0 {
		start = 0
	}
	value := strings.TrimSpace(string(runes[start : start+max]))
	if start > 0 {
		value = "…" + value
	}
	if start+max < len(runes) {
		value += "…"
	}
	return value
}

func formatOutline(p sourcePage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "total_bytes=%d\nmax_bytes=%d\n", len(p.raw), pageWriteLimit(len(p.raw)))
	for _, s := range p.Sections {
		if s.Level > 0 {
			fmt.Fprintf(&b, "%s%s  (%d bytes)\n", strings.Repeat("  ", s.Level-1), s.Heading, len(s.Text))
		}
	}
	return b.String()
}
