package knowledge

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

const (
	fieldTitle = iota
	fieldHeading
	fieldAliases
	fieldTopics
	fieldSummary
	fieldBody
)

var anchorShape = lazyre.New(`^(?:(?:[a-z0-9]*[a-z][a-z0-9]*[0-9][a-z0-9]*|[a-z0-9]*[0-9][a-z0-9]*[a-z][a-z0-9]*)|[a-z0-9]+(?:[_./][a-z0-9-]+)+)$`)

type preparedSearch struct {
	graph             recallGraph
	pages             []Page
	chunks            []searchChunk
	frequency         map[string]int
	bodyWeights       map[string]float64
	averageBodyLength float64
	aliases           []rankAlias
	graphAliases      []rankAlias
	headings          map[string]int
	lexicon           *lexicon
}

type rankAlias struct {
	kind  string
	key   string
	words []string
}

func prepareSearch(pages []Page) preparedSearch {
	p := preparedSearch{pages: pages, graph: buildRecallGraph(pages), frequency: map[string]int{},
		bodyWeights: map[string]float64{}, headings: map[string]int{}}
	if len(pages) > 0 {
		p.lexicon = pages[0].lexicon
	}
	bodyDF := map[string]int{}
	headingOwners := map[string]map[string]bool{}
	totalBody := 0
	for _, page := range pages {
		for _, alias := range append([]string{page.Metadata.EntityID, page.Metadata.Title}, page.Metadata.Aliases...) {
			if ts := p.lexicon.tokenize(alias); len(ts) > 0 && page.Metadata.EntityID != "" {
				p.aliases = append(p.aliases, rankAlias{"entity", page.Metadata.EntityID, ts})
				p.graphAliases = append(p.graphAliases, rankAlias{"entity", page.Metadata.EntityID, ts})
			}
		}
		if page.Metadata.EntityID != "" && page.Metadata.EntityType != "feishu_doc" {
			if ts := p.lexicon.tokenize(page.Metadata.Project); len(ts) > 0 {
				p.graphAliases = append(p.graphAliases, rankAlias{"entity", page.Metadata.EntityID, ts})
			}
		}
		// All sections share the page's tier for this snapshot. Staleness still uses the query clock.
		pageTier := sync.OnceValue(func() FreshnessTier { return freshnessTier(page) })
		for _, section := range page.Sections {
			fields := section.Fields
			if fields == nil {
				fields = fieldsFor(page, section)
			}
			headingKey := wordKey(fields[fieldHeading].Words)
			if headingKey != "" {
				if headingOwners[headingKey] == nil {
					headingOwners[headingKey] = map[string]bool{}
				}
				headingOwners[headingKey][page.Path] = true
			}
			seen := map[string]bool{}
			for i, field := range fields {
				if i == fieldAliases {
					continue
				}
				for token := range field.Words {
					seen[token] = true
				}
			}
			for token := range seen {
				p.frequency[token]++
			}
			for token := range fields[fieldBody].Words {
				bodyDF[token]++
			}
			totalBody += fields[fieldBody].Length
			p.chunks = append(p.chunks, searchChunk{page: page, pageTier: pageTier, section: section, fields: fields,
				headingKey: headingKey, searchable: strings.ToLower(page.Metadata.Title + "\n" + section.Heading + "\n" + section.Text)})
		}
	}
	for key, owners := range headingOwners {
		p.headings[key] = len(owners)
	}
	if p.lexicon != nil {
		for _, kind := range []struct {
			name   string
			values map[string][]string
		}{{"domain", p.lexicon.domains}, {"project", p.lexicon.projects}} {
			for _, key := range sortedKeys(kind.values) {
				for _, alias := range kind.values[key] {
					if ts := p.lexicon.tokenize(alias); len(ts) > 0 {
						p.aliases = append(p.aliases, rankAlias{kind.name, key, ts})
					}
				}
			}
		}
	}
	n := float64(len(p.chunks))
	p.averageBodyLength = float64(totalBody) / max(1, n)
	var sum float64
	for word, count := range bodyDF {
		df := float64(count)
		value := math.Log((n - df + .5) / (df + .5))
		p.bodyWeights[word] = value
		sum += value
	}
	floor := .25 * sum / max(1, float64(len(bodyDF)))
	for word, value := range p.bodyWeights {
		if value < 0 {
			p.bodyWeights[word] = floor
		}
	}
	return p
}

func wordKey[V any](set map[string]V) string { return strings.Join(sortedKeys(set), "\x00") }

type weightedToken struct {
	word   string
	weight float64
	rare   bool
	anchor bool
	known  bool
}

type rankQuery struct {
	words       []weightedToken
	terms       map[string]bool
	identifiers map[string]bool
	phrases     []string
	meanWeight  float64
	rareWeight  float64
	rareCount   int
	grounded    bool
}

func (p preparedSearch) query(query string) rankQuery {
	q := rankQuery{terms: map[string]bool{}, identifiers: preserved(query), grounded: len(p.chunks) >= 20}
	n := float64(max(1, len(p.chunks)))
	sequence := []string{}
	for _, word := range p.lexicon.tokenize(query) {
		if q.terms[word] {
			continue
		}
		q.terms[word] = true
		sequence = append(sequence, word)
		freq := float64(p.frequency[word])
		t := weightedToken{word: word, weight: math.Log((n+1)/(freq+.5)) + 1, rare: freq/n < .3, known: freq > 0}
		t.anchor = t.rare && freq/n < .1 && (anchorShape.MatchString(word) ||
			p.lexicon != nil && p.lexicon.terms[word] && strings.Contains(word, "-"))
		q.words = append(q.words, t)
		q.meanWeight += t.weight
		if t.rare {
			q.rareWeight += t.weight
			q.rareCount++
		}
	}
	q.meanWeight /= float64(max(1, len(q.words)))
	for width := 2; width <= min(4, len(sequence)); width++ {
		for start := 0; start+width <= len(sequence); start++ {
			for _, sep := range []string{"", " "} {
				phrase := strings.Join(sequence[start:start+width], sep)
				if utf8.RuneCountInString(phrase) >= 4 && !slices.Contains(q.phrases, phrase) {
					q.phrases = append(q.phrases, phrase)
				}
			}
		}
	}
	return q
}

// exactMatches is how the query names each page it names, by path, and the domains those pages suggest.
func (p preparedSearch) exactMatches(q rankQuery, opts SearchOptions) (map[string]string, []string, string) {
	groups := map[string][]rankAlias{}
	for _, alias := range p.aliases {
		if !slices.ContainsFunc(alias.words, func(t string) bool { return !q.terms[t] }) {
			key := strings.Join(alias.words, " ")
			groups[key] = append(groups[key], alias)
		}
	}
	entities, projects, domainNames := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, group := range groups {
		ref := group[0]
		if len(group) > 1 && ref.kind != "domain" {
			continue
		}
		if slices.ContainsFunc(group, func(a rankAlias) bool { return a.key != ref.key || a.kind != ref.kind }) {
			continue
		}
		switch ref.kind {
		case "entity":
			entities[ref.key] = true
		case "project":
			projects[ref.key] = true
		case "domain":
			domainNames[ref.key] = true
		}
	}
	priority := map[string]int{"entity_alias": 6, "project_alias": 5, "title": 4, "heading": 3, "identifier": 2}
	kinds := map[string]string{}
	owners := map[string]string{} // the domain of each page in kinds
	for _, c := range p.chunks {
		m := c.page.Metadata
		if !opts.accepts(c.page) {
			continue
		}
		kind := ""
		switch {
		case entities[m.EntityID]:
			kind = "entity_alias"
		case projects[m.Project] && slices.Contains([]string{"project", "repo", "service"}, m.EntityType):
			kind = "project_alias"
		case contained(c.fields[fieldTitle].Words, q.terms):
			kind = "title"
		case p.headings[c.headingKey] == 1 && headingMatch(c, q):
			kind = "heading"
		case q.identifiers[strings.ToLower(m.EntityID)] || q.identifiers[strings.TrimPrefix(strings.ToLower(m.EntityID), m.EntityType+":")]:
			kind = "identifier"
		}
		if priority[kind] > priority[kinds[c.page.Path]] {
			kinds[c.page.Path], owners[c.page.Path] = kind, m.Domain
		}
	}
	if len(opts.Domains) > 0 {
		return kinds, opts.Domains, "explicit"
	}
	weights := map[string]float64{"entity_alias": 5, "project_alias": 4, "title": 2, "heading": 1.5, "identifier": 1}
	votes := map[string]float64{}
	tier := "medium"
	for name, kind := range kinds {
		domain := owners[name]
		if domain != "" {
			votes[domain] += weights[kind]
		}
		if domain != "" && (kind == "entity_alias" || kind == "project_alias") {
			tier = "high"
		}
	}
	if len(votes) == 0 {
		for domain := range domainNames {
			votes[domain] = 3
		}
	}
	domains := sortedKeys(votes)
	if len(domains) == 0 {
		return kinds, domains, "none"
	}
	slices.SortStableFunc(domains, func(a, b string) int { return cmp.Compare(votes[b], votes[a]) })
	threshold := votes[domains[0]] * .6
	domains = slices.DeleteFunc(domains, func(domain string) bool { return votes[domain] < threshold })
	if opts.NoRelated {
		return kinds, domains[:1], tier
	}
	return kinds, domains[:min(2, len(domains))], tier
}

func contained(words map[string]int, query map[string]bool) bool {
	if len(words) == 0 {
		return false
	}
	for word := range words {
		if !query[word] {
			return false
		}
	}
	return true
}

func headingMatch(c searchChunk, q rankQuery) bool {
	heading, title := c.fields[fieldHeading].Words, c.fields[fieldTitle].Words
	if !contained(heading, q.terms) {
		return false
	}
	if len(heading) == len(q.words) {
		return true
	}
	if !contained(title, q.terms) {
		return false
	}
	for word := range q.terms {
		if heading[word] == 0 && title[word] == 0 {
			return false
		}
	}
	return true
}

func (p preparedSearch) chunkScore(c searchChunk, q rankQuery, kind string, domains []string, graph float64, now time.Time, tier string) ScoredHit {
	var body, rareOverlap, lexical float64
	var termCount, rareMatched int
	var anchor, anchorMatched, anchorInStructure bool
	var fieldCredit [6]float64
	for _, t := range q.words {
		present, structured := false, false
		for i, field := range c.fields {
			if i == fieldAliases || field.Words[t.word] == 0 {
				continue
			}
			present = true
			structured = structured || i == fieldTitle || i == fieldHeading || i == fieldTopics
			if !q.grounded || q.rareCount == 0 || t.rare {
				fieldCredit[i] += t.weight
			}
		}
		anchor = anchor || t.anchor
		anchorMatched = anchorMatched || t.anchor && present
		anchorInStructure = anchorInStructure || t.anchor && t.known && structured
		if present {
			termCount++
			if t.rare {
				rareMatched++
				rareOverlap += t.weight
			}
		}
		field := c.fields[fieldBody]
		if freq := float64(field.Words[t.word]); freq > 0 && p.averageBodyLength > 0 {
			body += p.bodyWeights[t.word] * freq * 2.5 / (freq + 1.5*(.25+.75*float64(field.Length)/p.averageBodyLength))
		}
	}
	coverage := float64(termCount) / float64(max(1, len(q.words)))
	if q.grounded && q.rareWeight > 0 {
		coverage = rareOverlap / q.rareWeight
	}
	rareShare := float64(rareMatched) / float64(max(1, q.rareCount))
	weights := [6]float64{14, 9, 0, 6, 3.5, 5}
	for i, credit := range fieldCredit {
		lexical += weights[i] * credit / max(q.meanWeight, .01)
	}
	lexical += max(0, math.Round(body*10000)/10000)
	// Scores grow with the number of words asked, so a short query is judged by how much of it a section covers.
	covers := q.grounded && coverage >= .5
	// A section that says too little of the query is a hit only as the best of a page the query names.
	weak := lexical < 9 && !covers || q.grounded && (q.rareCount == 0 || rareShare < .34 && coverage < .34 && !anchorInStructure)
	if weak && kind == "" {
		return ScoredHit{}
	}
	reasons := []string{fmt.Sprintf("coverage:%.2f", coverage)}
	if kind != "" {
		lexical += 45
		reasons = slices.Insert(reasons, 0, "exact")
	}
	m := c.page.Metadata
	aligned := len(domains) == 0 || m.Domain == "" || slices.Contains(domains, m.Domain)
	if !aligned && rareShare < .5 && lexical < 14.4 {
		return ScoredHit{}
	}
	score := lexical
	switch {
	case slices.Contains(domains, m.Domain):
		score += 4
	case !aligned:
		score -= 2
	}
	phrases := 0
	for _, phrase := range q.phrases {
		if strings.Contains(c.searchable, phrase) {
			phrases++
		}
	}
	score += min(6, float64(phrases)*3)
	switch m.Role {
	case "runbook", "decision", "qa", "incident":
		score += 6
	case "reference":
		score += 1.5
	}
	if slices.ContainsFunc(m.Source, func(s string) bool { return s != "" && s != "migrated" }) {
		score += 3
	}
	if m.Status != "current" {
		score -= 25
	}
	if graph > 0 {
		score += min(8, graph)
		reasons = append(reasons, "entity relation")
	}
	switch ratio := float64(termCount) / float64(max(1, len(q.words))); {
	case ratio >= .5:
		score += 4
	case ratio >= .3:
		score += 2
	}
	switch {
	case anchorInStructure:
		score += 10
		reasons = append(reasons, "anchor")
	case anchor && !anchorMatched:
		score -= 8
		reasons = append(reasons, "anchor_missing")
	}
	score += min(4, math.Log1p(float64(utf8.RuneCountInString(c.section.Text)))/4)
	if score < 11.7 {
		return ScoredHit{}
	}
	confidence := "medium"
	if !(anchor && !anchorMatched) && (kind != "" && score >= 13.5 || coverage >= .5 && score >= 18) {
		confidence = "high"
	}
	match := "lexical"
	if kind != "" {
		match = "exact"
	}
	status := m.Status
	if status == "current" {
		status = ""
	}
	section := c.section
	return ScoredHit{Score: score, Anchored: anchorInStructure, weak: weak, covers: covers, text: sectionBody(section), Coverage: coverage, EntityID: m.EntityID, Project: m.Project, RoutingTier: tier,
		Hit: Hit{Path: c.page.Path, Title: m.Title, Heading: section.Heading, LineStart: section.Start, LineEnd: section.End,
			Domain: m.Domain, Summary: m.Summary, Confidence: confidence, MatchType: match,
			EntityType: m.EntityType, Role: m.Role, LastConfirmed: m.LastConfirmed, Source: m.Source,
			Status: status, SupersededBy: m.SupersededBy, Stale: staleByDate(m, now, c.pageTier), Disputed: len(m.Disputed), Reasons: reasons}}
}

// setSnippet locates the query's most telling word only in sections that will be returned.
func (h *ScoredHit) setSnippet(q rankQuery) {
	lower := strings.ToLower(h.text)
	var telling float64
	for _, t := range q.words {
		if at := strings.Index(lower, t.word); t.weight > telling && at >= 0 && at < len(h.text) {
			h.offset, telling = at, t.weight
		}
	}
	h.Snippet = snippet(h.text, h.offset, 520)
}

func (p preparedSearch) selectHits(q rankQuery, opts SearchOptions, domains []string, tier string, exact map[string]string, boost map[string]float64, now time.Time) []ScoredHit {
	grouped := map[string][]ScoredHit{}
	for _, c := range p.chunks {
		if !opts.accepts(c.page) {
			continue
		}
		hit := p.chunkScore(c, q, exact[c.page.Path], domains, boost[c.page.Metadata.EntityID], now, tier)
		if hit.Score > 0 {
			grouped[hit.Path] = append(grouped[hit.Path], hit)
		}
	}
	type document struct {
		hits  []ScoredHit
		score float64
	}
	var ranked []document
	for _, hits := range grouped {
		slices.SortStableFunc(hits, func(a, b ScoredHit) int { return cmp.Compare(b.Score, a.Score) })
		hits = append(hits[:1], slices.DeleteFunc(hits[1:], func(h ScoredHit) bool { return h.weak })...)
		score := hits[0].Score + min(2, .5*float64(len(hits)-1))
		if !q.grounded || score >= 40 || slices.ContainsFunc(hits, func(h ScoredHit) bool { return h.Anchored || h.covers }) {
			ranked = append(ranked, document{hits, score})
		}
	}
	slices.SortFunc(ranked, func(a, b document) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(b.hits[0].Score, a.hits[0].Score), cmp.Compare(a.hits[0].Path, b.hits[0].Path))
	})
	result := []ScoredHit{}
	for index := 0; index < 2 && len(result) < opts.Top; index++ {
		for _, doc := range ranked {
			if index >= len(doc.hits) {
				continue
			}
			hit := doc.hits[index]
			hit.DocScore = doc.score
			hit.setSnippet(q)
			result = append(result, hit)
			if len(result) == opts.Top {
				break
			}
		}
	}
	return result
}

func (p preparedSearch) graphSeeds(q rankQuery) map[string]bool {
	seeds := map[string]bool{}
	for _, a := range p.graphAliases {
		if seeds[a.key] {
			continue
		}
		overlap := 0
		for _, word := range a.words {
			if q.terms[word] {
				overlap++
			}
		}
		if float64(overlap)/float64(len(a.words)) >= .7 {
			seeds[a.key] = true
		}
	}
	return seeds
}
