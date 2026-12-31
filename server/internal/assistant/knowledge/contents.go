package knowledge

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	catalogWindow            = 30 * 24 * time.Hour
	catalogReaderSlots       = 6
	catalogTitleSlots        = 2
	catalogMaxEntries        = 8
	catalogMaxBytes          = 800
	catalogTitleMaxBytes     = 72
	catalogTitleMinBytes     = 16
	compactionReadMaxEntries = 12
	// MainRolloverPages is the number of most-opened Main knowledge pages included in rollover/compaction handoffs.
	MainRolloverPages = 5
)

// catalog builds the per-dispatch L1 catalog (at most 8 entries, <=800 bytes): up to 6 most-opened pages in the last
// 30 days from knowledge_reads (split evenly across matched repos) plus up to 2 from task-title search, with
// missing-name staleness hints on each entry.
func (d *Domain) catalog(ctx context.Context, repos []string, title string) []prompts.CatalogPage {
	if d == nil || !d.store.Mounted() {
		return nil
	}
	pages, err := d.store.CurrentPages(ctx)
	if err != nil || len(pages) == 0 {
		return nil
	}
	picked := d.topReadPaths(ctx, pages, repos, catalogReaderSlots)
	picked = append(picked, d.titleSearchPaths(ctx, pages, title, picked, catalogTitleSlots)...)
	if len(picked) > catalogMaxEntries {
		picked = picked[:catalogMaxEntries]
	}
	if len(picked) == 0 {
		return nil
	}
	return d.buildCatalogPages(ctx, pages, picked, catalogMaxEntries, catalogMaxBytes, prompts.RenderCatalog)
}

// topReadPaths ranks pages by unique session reads in the last 30 days: each session's vote is split evenly across
// the repositories it worked in, and when multiple repos match the incoming task, slots are split evenly round-robin.
func (d *Domain) topReadPaths(ctx context.Context, pages map[string]engine.PageSummary, repos []string, limit int) []string {
	if d.memory == nil || limit <= 0 {
		return nil
	}
	records, err := d.memory.KnowledgeReadsWithToldSince(ctx, d.now().Add(-catalogWindow))
	if err != nil {
		d.logf("knowledge: read history: %v", err)
		return nil
	}
	type sessionReads struct {
		hasTold bool
		repos   []string
		pages   map[string]bool
	}
	bySession := map[string]*sessionReads{}
	for _, r := range records {
		if _, ok := pages[r.Page]; !ok {
			continue
		}
		sk := r.MachineID + "\x00" + r.SessionID
		st := bySession[sk]
		if st == nil {
			st = &sessionReads{pages: map[string]bool{}}
			if len(r.Told) > 0 {
				var kept heard
				if json.Unmarshal(r.Told, &kept) == nil {
					st.hasTold = true
					st.repos = kept.Repos
				}
			}
			bySession[sk] = st
		}
		st.pages[r.Page] = true
	}
	if len(repos) == 0 {
		scores := map[string]float64{}
		for _, st := range bySession {
			if !st.hasTold || len(st.repos) > 0 {
				continue
			}
			for page := range st.pages {
				scores[page] += 1
			}
		}
		return sortScoredPaths(scores, limit)
	}
	ranked := make([][]string, len(repos))
	for i, target := range repos {
		scores := map[string]float64{}
		for _, st := range bySession {
			if len(st.repos) == 0 || !slices.Contains(st.repos, target) {
				continue
			}
			weight := 1.0 / float64(len(st.repos))
			for page := range st.pages {
				scores[page] += weight
			}
		}
		ranked[i] = sortScoredPaths(scores, 0)
	}
	var picked []string
	seen := map[string]bool{}
	cursor := make([]int, len(ranked))
	for len(picked) < limit {
		progressed := false
		for i, list := range ranked {
			for cursor[i] < len(list) && seen[list[cursor[i]]] {
				cursor[i]++
			}
			if cursor[i] < len(list) {
				p := list[cursor[i]]
				cursor[i]++
				seen[p] = true
				picked = append(picked, p)
				progressed = true
				if len(picked) == limit {
					break
				}
			}
		}
		if !progressed {
			break
		}
	}
	return picked
}

func sortScoredPaths(scores map[string]float64, limit int) []string {
	if len(scores) == 0 {
		return nil
	}
	paths := slices.Collect(maps.Keys(scores))
	slices.SortFunc(paths, func(a, b string) int {
		return cmp.Or(cmp.Compare(scores[b], scores[a]), cmp.Compare(a, b))
	})
	if limit > 0 && len(paths) > limit {
		return paths[:limit]
	}
	return paths
}

func (d *Domain) titleSearchPaths(ctx context.Context, pages map[string]engine.PageSummary, title string, exclude []string, limit int) []string {
	title = strings.TrimSpace(pageWords(title))
	if title == "" || limit <= 0 {
		return nil
	}
	res, err := d.store.Search(ctx, title, engine.SearchOptions{Top: catalogMaxEntries})
	if err != nil {
		return nil
	}
	hits := make([]engine.Hit, 0, 1+len(res.RelatedHits))
	if res.TopHit != nil {
		hits = append(hits, *res.TopHit)
	}
	hits = append(hits, res.RelatedHits...)
	var out []string
	for _, h := range hits {
		if _, ok := pages[h.Path]; !ok || slices.Contains(exclude, h.Path) || slices.Contains(out, h.Path) {
			continue
		}
		out = append(out, h.Path)
		if len(out) == limit {
			break
		}
	}
	return out
}

// SessionReadPages returns the current knowledge pages opened by session on machine so far, for post-compaction recovery.
func (d *Domain) SessionReadPages(ctx context.Context, machine, session string) []prompts.CatalogPage {
	if d == nil || !d.store.Mounted() || d.memory == nil || session == "" {
		return nil
	}
	paths, err := d.memory.KnowledgeReadsBySession(ctx, machine, session)
	if err != nil {
		d.logf("knowledge: session reads: %v", err)
		return nil
	}
	if len(paths) == 0 {
		return nil
	}
	pages, err := d.store.CurrentPages(ctx)
	if err != nil || len(pages) == 0 {
		return nil
	}
	var current []string
	for _, p := range paths {
		if _, ok := pages[p]; ok && !slices.Contains(current, p) {
			current = append(current, p)
			if len(current) == compactionReadMaxEntries {
				break
			}
		}
	}
	if len(current) == 0 {
		return nil
	}
	return d.buildCatalogPages(ctx, pages, current, compactionReadMaxEntries, catalogMaxBytes, func(ps []prompts.CatalogPage) string {
		return prompts.RenderWorkingKnowledge(prompts.WorkingKnowledge{ReadPages: ps})
	})
}

func (d *Domain) sessionReadPagesByKey(ctx context.Context, key string) []prompts.CatalogPage {
	machine, session, ok := strings.Cut(key, "/")
	if !ok || session == "" {
		return nil
	}
	return d.SessionReadPages(ctx, machine, session)
}

// TopMainPages returns the limit most-opened current knowledge pages by Main sessions in the last 30 days.
func (d *Domain) TopMainPages(ctx context.Context, sessions []string, limit int) []prompts.CatalogPage {
	if d == nil || !d.store.Mounted() || d.memory == nil || len(sessions) == 0 || limit <= 0 {
		return nil
	}
	want := make(map[string]bool, len(sessions))
	for _, sid := range sessions {
		if sid != "" {
			want[sid] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	records, err := d.memory.KnowledgeReadsWithToldSince(ctx, d.now().Add(-catalogWindow))
	if err != nil {
		d.logf("knowledge: main read history: %v", err)
		return nil
	}
	pages, err := d.store.CurrentPages(ctx)
	if err != nil || len(pages) == 0 {
		return nil
	}
	type stat struct {
		sessions map[string]bool
		latest   time.Time
	}
	byPage := map[string]*stat{}
	for _, r := range records {
		if !want[r.SessionID] {
			continue
		}
		if _, ok := pages[r.Page]; !ok {
			continue
		}
		st := byPage[r.Page]
		if st == nil {
			st = &stat{sessions: map[string]bool{}}
			byPage[r.Page] = st
		}
		st.sessions[r.MachineID+"\x00"+r.SessionID] = true
		if r.ReadAt.After(st.latest) {
			st.latest = r.ReadAt
		}
	}
	if len(byPage) == 0 {
		return nil
	}
	ranked := slices.Collect(maps.Keys(byPage))
	slices.SortFunc(ranked, func(a, b string) int {
		sa, sb := byPage[a], byPage[b]
		return cmp.Or(cmp.Compare(len(sb.sessions), len(sa.sessions)), sb.latest.Compare(sa.latest), cmp.Compare(a, b))
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	return d.buildCatalogPages(ctx, pages, ranked, limit, catalogMaxBytes, prompts.RenderCatalog)
}

func (d *Domain) buildCatalogPages(ctx context.Context, pages map[string]engine.PageSummary, paths []string, maxEntries, maxBytes int, renderFn func([]prompts.CatalogPage) string) []prompts.CatalogPage {
	missing := d.store.MissingNames(ctx, paths)
	candidates := make([]prompts.CatalogPage, 0, len(paths))
	for _, p := range paths {
		meta, ok := pages[p]
		if !ok || meta.ID == "" {
			continue
		}
		title := strings.Join(strings.Fields(meta.Title), " ")
		if title == "" {
			title = meta.ID
		}
		candidates = append(candidates, prompts.CatalogPage{
			ID:           meta.ID,
			Title:        title,
			MissingNames: missing[p],
		})
	}
	return fitCatalog(candidates, maxEntries, maxBytes, renderFn)
}

func fitCatalog(candidates []prompts.CatalogPage, maxEntries, maxBytes int, renderFn func([]prompts.CatalogPage) string) []prompts.CatalogPage {
	var out []prompts.CatalogPage
	for _, entry := range candidates {
		if len(out) == maxEntries {
			break
		}
		entry.Title = textfmt.ClipBytes(entry.Title, catalogTitleMaxBytes)
		trial := append(out, entry)
		if n := len(renderFn(trial)); n <= maxBytes {
			out = trial
			continue
		} else if excess := n - maxBytes; len(entry.Title)-excess >= catalogTitleMinBytes {
			entry.Title = textfmt.ClipBytes(entry.Title, len(entry.Title)-excess)
			trial[len(trial)-1] = entry
			if len(renderFn(trial)) <= maxBytes {
				out = trial
				continue
			}
		}
		break
	}
	return out
}
