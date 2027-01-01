package knowledge

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
)

type SearchOptions struct {
	Filter
	Top       int
	Refresh   bool
	Full      bool
	Debug     bool
	Explain   bool
	NoRelated bool
}

type Hit struct {
	Rank          int      `json:"rank,omitempty"`
	Path          string   `json:"path"`
	Title         string   `json:"title"`
	Heading       string   `json:"heading,omitempty"`
	LineStart     int      `json:"line_start,omitempty"`
	LineEnd       int      `json:"line_end,omitempty"`
	Domain        string   `json:"domain"`
	Summary       string   `json:"summary"`
	Snippet       string   `json:"snippet"`
	Confidence    string   `json:"confidence"`
	MatchType     string   `json:"match_type,omitempty"`
	EntityType    string   `json:"entity_type,omitempty"`
	Role          string   `json:"role,omitempty"`
	LastConfirmed string   `json:"last_confirmed,omitempty"`
	Source        []string `json:"source,omitempty"`
	Status        string   `json:"status,omitempty"`
	SupersededBy  string   `json:"superseded_by,omitempty"`
	Stale         bool     `json:"stale,omitempty"`
	Disputed      int      `json:"disputed,omitempty"`
	Reasons       []string `json:"reasons,omitempty"`
}

type RelatedEntity struct {
	EntityID   string `json:"entity_id"`
	Title      string `json:"title"`
	EntityType string `json:"entity_type"`
	Path       string `json:"path"`
}

type Focus struct {
	Domains     []string `json:"domains"`
	ResultCount int      `json:"result_count"`
}

type Results struct {
	Query           string          `json:"query,omitempty"`
	Focus           Focus           `json:"focus,omitzero"`
	TopHit          *Hit            `json:"top_hit"`
	RelatedHits     []Hit           `json:"related_hits"`
	RelatedEntities []RelatedEntity `json:"related_entities,omitzero"`
	NextQueries     []string        `json:"next_queries,omitzero"`
	Hint            string          `json:"hint,omitempty"`
}

type ScoredHit struct {
	Hit
	Score            float64 `json:"score"`
	DocScore         float64 `json:"doc_score"`
	Coverage         float64 `json:"meaningful_coverage"`
	EntityID         string  `json:"entity_id"`
	Project          string  `json:"project"`
	RoutingTier      string  `json:"routing_tier"`
	Anchored         bool    `json:"-"`
	weak, covers     bool
	text             string // the section, for a snippet around offset
	offset           int
	ScoreMargin      float64 `json:"score_margin"`
	ConfirmedAgeDays *int    `json:"confirmed_age_days"`
}

type SearchResult struct {
	Results
	Scored      []ScoredHit        `json:"-"`
	Graph       SearchGraph        `json:"-"`
	Exact       []ExactCandidate   `json:"-"`
	RoutingTier string             `json:"-"`
	Timings     map[string]float64 `json:"-"`
}

type searchChunk struct {
	page       Page
	pageTier   func() FreshnessTier
	section    Section
	fields     []searchField
	headingKey string
	searchable string
}
type searchField struct {
	Words  map[string]int
	Length int
	Weight float64
}

type fieldInput struct {
	text   string
	weight float64
}

// fieldInputs is everything a section is tokenized from, in field order.
func fieldInputs(p Page, s Section) []fieldInput {
	return []fieldInput{
		{p.Metadata.Title, 3}, {s.Heading, 2.6},
		{strings.Join(p.Metadata.Aliases, " ") + " " + p.Metadata.EntityID, 4},
		{strings.Join(p.Metadata.Topics, " "), 2},
		{p.Metadata.Summary, 1.1}, {s.Text, 1},
	}
}

func fieldsFor(p Page, s Section) []searchField {
	if p.lexicon != nil && p.lexicon.observe != nil {
		p.lexicon.observe("tokenize", p.Path)
	}
	inputs := fieldInputs(p, s)
	fields := make([]searchField, len(inputs))
	for i, input := range inputs {
		words := p.lexicon.tokenize(input.text)
		field := searchField{Words: make(map[string]int), Length: len(words), Weight: input.weight}
		for _, word := range words {
			field.Words[word]++
		}
		fields[i] = field
	}
	return fields
}

func (e *Engine) Search(ctx context.Context, query string, opts SearchOptions) (SearchResult, error) {
	if !meaningfulTerms(query) || opts.Top < 1 {
		return SearchResult{}, errors.New("search requires a query and a positive result limit")
	}
	var result SearchResult
	if opts.Refresh {
		// Refreshing is a write; the search itself then reads like any other.
		if err := e.Sync(ctx, false); err != nil {
			return result, err
		}
	}
	err := e.view(ctx, func(r repo) error {
		indexStart := time.Now()
		query = redact(query, r.Path)
		corpus, err := e.indexed(ctx, r)
		if err != nil {
			return err
		}
		ranker := corpus.ranker()
		indexTime := msSince(indexStart)
		result = ranker.rank(query, opts, e.now())
		if result.Timings != nil {
			result.Timings["index_currentness"] = indexTime
		}
		return nil
	})
	return result, err
}

func (p preparedSearch) rank(query string, opts SearchOptions, now time.Time) SearchResult {
	result := SearchResult{
		Results: Results{
			Query: query, Focus: Focus{Domains: []string{}}, RelatedHits: []Hit{},
			RelatedEntities: []RelatedEntity{}, NextQueries: []string{},
		},
		Scored: []ScoredHit{},
	}
	stage := time.Now()
	q := p.query(query)
	if opts.Debug || opts.Explain {
		result.Timings = map[string]float64{"query_analysis": msSince(stage)}
	}
	stage = time.Now()
	exactMatches, domains, tier := p.exactMatches(q, opts)
	seeds := p.graphSeeds(q)
	boost, depths, related := p.graph.weights(seeds)
	if result.Timings != nil {
		result.Timings["candidate_generation"] = msSince(stage)
	}
	result.Focus.Domains = domains
	result.RoutingTier = tier
	if opts.Debug || opts.Explain {
		result.Graph = graphPayload(p.pages, seeds, boost, depths)
		result.Exact = []ExactCandidate{}
		for _, page := range p.pages {
			if kind := exactMatches[page.Path]; kind != "" {
				m := page.Metadata
				result.Exact = append(result.Exact, ExactCandidate{Path: page.Path, Title: m.Title, Domain: m.Domain, Project: m.Project, EntityID: m.EntityID, Kind: kind})
			}
		}
	}

	stage = time.Now()
	result.Scored = p.selectHits(q, opts, domains, tier, exactMatches, boost, now)
	if result.Timings != nil {
		result.Timings["scoring_ranking"] = msSince(stage)
	}
	stage = time.Now()
	var margin float64
	if len(result.Scored) > 1 {
		margin = result.Scored[0].Score - result.Scored[1].Score
	}
	for i := range result.Scored {
		scored := &result.Scored[i]
		if opts.Debug || opts.Explain {
			scored.ScoreMargin = margin
			if confirmed, err := time.Parse(time.DateOnly, scored.LastConfirmed); err == nil && !now.IsZero() {
				age := int(now.UTC().Truncate(24*time.Hour).Sub(confirmed) / (24 * time.Hour))
				scored.ConfirmedAgeDays = &age
			}
		}
		h := &scored.Hit
		h.Rank = i + 1
		compact := *h
		if compact.Heading == compact.Title {
			compact.Heading = ""
		}
		if !opts.Explain {
			compact.Reasons = nil
		}
		if !opts.Full {
			nSummary, nSnippet := 120, 120
			if i == 0 {
				nSummary, nSnippet = 240, 280
			}
			compact.Summary = snippet(compact.Summary, 0, nSummary)
			compact.Snippet = snippet(scored.text, scored.offset, nSnippet)
		}
		if i == 0 {
			result.TopHit = &compact
		} else {
			result.RelatedHits = append(result.RelatedHits, compact)
		}
	}
	result.Focus.ResultCount = len(result.Scored)
	for _, p := range related[:min(3, len(related))] {
		result.RelatedEntities = append(result.RelatedEntities, RelatedEntity{
			EntityID: p.Metadata.EntityID, Title: p.Metadata.Title, EntityType: p.Metadata.EntityType, Path: p.Path,
		})
		if p.Metadata.Title != "" && !exact(query, p.Metadata.Title) {
			result.NextQueries = append(result.NextQueries, strings.TrimSpace(query+" "+p.Metadata.Title))
		}
	}
	if len(result.NextQueries) == 0 && result.TopHit != nil && !exact(query, result.TopHit.Title) {
		result.NextQueries = append(result.NextQueries, strings.TrimSpace(query+" "+result.TopHit.Title))
	}
	if result.TopHit == nil || result.TopHit.Confidence != "high" {
		result.Hint = "Try stable identifiers and relevant keywords in both languages."
	}
	if result.Timings != nil {
		result.Timings["payload_format"] = msSince(stage)
	}
	return result
}

func exact(query, phrase string) bool {
	phrase = strings.TrimSpace(strings.ToLower(phrase))
	query = strings.TrimSpace(strings.ToLower(query))
	if phrase == "" {
		return false
	}
	if strings.ContainsFunc(phrase, func(c rune) bool { return unicode.Is(unicode.Han, c) }) {
		return strings.Contains(query, phrase)
	}
	clean := func(s string) string { return " " + strings.Join(terms(s), " ") + " " }
	return len(terms(phrase)) > 0 && strings.Contains(clean(query), clean(phrase))
}
