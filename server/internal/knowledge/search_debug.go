package knowledge

import (
	"encoding/json"
	"strings"
	"time"
)

type ExactCandidate struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	Domain    string `json:"domain"`
	Project   string `json:"project"`
	EntityID  string `json:"entity_id"`
	Kind      string `json:"match_kind"`
	Ambiguous bool   `json:"ambiguous"`
	Ambiguity int    `json:"ambiguity_count"`
}

type GraphNode struct {
	RelatedEntity
	Name  string  `json:"name"`
	Score float64 `json:"score"`
	Depth int     `json:"depth"`
}

type SearchGraph struct {
	Seeds     []GraphNode `json:"seed_entities"`
	Neighbors []GraphNode `json:"expanded_entities"`
	Paths     []string    `json:"relation_paths"`
	Targets   []GraphNode `json:"targets"`
	Terms     []string    `json:"expanded_terms"`
}

type DebugSearch struct {
	Query   string   `json:"query"`
	Domains []string `json:"domains"`
	Route   struct {
		Domains []string `json:"domains"`
		Tier    string   `json:"routing_tier"`
	} `json:"route"`
	Graph    SearchGraph        `json:"graph"`
	Exact    []ExactCandidate   `json:"exact_candidates"`
	Results  []ScoredHit        `json:"results"`
	Related  []RelatedEntity    `json:"related_entities"`
	Next     []string           `json:"next_queries"`
	Expanded []string           `json:"bounded_expansion_terms"`
	Terms    []string           `json:"expanded_terms"`
	Timings  map[string]float64 `json:"timings_ms"`
}

func (r SearchResult) DebugPayload() DebugSearch {
	out := DebugSearch{Query: r.Query, Domains: r.Focus.Domains, Graph: r.Graph, Exact: r.Exact,
		Results: r.Scored, Related: r.RelatedEntities, Next: r.NextQueries,
		Expanded: r.Graph.Terms[:min(2, len(r.Graph.Terms))], Terms: r.Graph.Terms, Timings: r.Timings}
	out.Route.Domains, out.Route.Tier = r.Focus.Domains, r.RoutingTier
	return out
}

func graphPayload(pages []Page, seeds map[string]bool, boost map[string]float64, depths map[string]int) SearchGraph {
	g := SearchGraph{Seeds: []GraphNode{}, Neighbors: []GraphNode{}, Paths: []string{}, Targets: []GraphNode{}, Terms: []string{}}
	for _, p := range pages {
		id := p.Metadata.EntityID
		if boost[id] == 0 {
			continue
		}
		node := GraphNode{RelatedEntity: RelatedEntity{EntityID: id, Title: p.Metadata.Title, EntityType: p.Metadata.EntityType, Path: p.Path},
			Name: p.Metadata.Title, Score: boost[id], Depth: depths[id]}
		if seeds[id] {
			node.Depth = 0
			g.Seeds = append(g.Seeds, node)
		} else if node.Depth == 1 {
			g.Terms = append(g.Terms, p.Metadata.Title)
		}
		g.Neighbors = append(g.Neighbors, node)
		g.Targets = append(g.Targets, node)
	}
	seen := map[string]bool{}
	for _, p := range pages {
		for _, edge := range p.Metadata.Relations {
			src, verb, dst := parseRelation(p.Metadata.EntityID, edge)
			if !seeds[src] && !seeds[dst] || boost[src]*boost[dst] == 0 {
				continue
			}
			label := strings.Join([]string{src, verb, dst}, " ")
			if !seen[label] {
				g.Paths = append(g.Paths, label)
				seen[label] = true
			}
		}
	}
	return g
}

func msSince(start time.Time) float64 { return float64(time.Since(start)) / float64(time.Millisecond) }

// MarshalJSON supplies the full debug shape without changing compact hits.
func (h ScoredHit) MarshalJSON() ([]byte, error) {
	type scored ScoredHit
	identifiers := []string{}
	for part := range strings.SplitSeq(h.EntityID, ":") {
		if part != "" {
			identifiers = append(identifiers, part)
		}
	}
	status := h.Status
	if status == "" {
		status = "current"
	}
	return json.Marshal(struct {
		scored
		Status          string   `json:"status"`
		Stale           bool     `json:"stale"`
		SupersededBy    string   `json:"superseded_by"`
		ContentType     string   `json:"content_type"`
		Identifiers     []string `json:"matched_identifiers"`
		RejectionReason string   `json:"rejection_reason"`
	}{scored(h), status, h.Stale, h.SupersededBy, kinds()[h.EntityType].Type, identifiers, ""})
}
