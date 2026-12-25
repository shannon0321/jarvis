package knowledge

type recallGraph struct {
	nodes    map[string]Page
	adjacent map[string][]graphEdge
}

type graphEdge struct {
	to     string
	weight float64
}

func buildRecallGraph(pages []Page) recallGraph {
	g := recallGraph{nodes: map[string]Page{}, adjacent: map[string][]graphEdge{}}
	for _, page := range pages {
		if page.Metadata.EntityID != "" {
			g.nodes[page.Metadata.EntityID] = page
		}
	}
	seen := map[[3]string]bool{}
	weights := map[string]float64{"member_of": 36, "collaborates_on": 34, "owns": 34, "maintains": 32, "asks_about": 28,
		"implemented_by": 30, "runs_on": 30, "depends_on": 28, "uses_infra": 28, "has_runbook": 32,
		"diagnosed_with": 36, "fixed_by": 28, "has_decision": 26, "uses_tool": 24, "supports": 22, "related_to": 18}
	for _, page := range pages {
		for _, relation := range page.Metadata.Relations {
			src, verb, dst := parseRelation(page.Metadata.EntityID, relation)
			key := [3]string{src, verb, dst}
			if src == dst || seen[key] || g.nodes[src].Path == "" || g.nodes[dst].Path == "" {
				continue
			}
			seen[key] = true
			weight := weights[verb]
			if weight == 0 {
				weight = 16
			}
			g.adjacent[src] = append(g.adjacent[src], graphEdge{dst, weight})
			g.adjacent[dst] = append(g.adjacent[dst], graphEdge{src, weight})
		}
	}
	return g
}

func (g recallGraph) weights(seeds map[string]bool) (map[string]float64, map[string]int, []Page) {
	type visit struct {
		id    string
		score float64
		depth int
	}
	queue := []visit{}
	reached := map[string]visit{}
	references := 0
	for _, id := range sortedKeys(seeds) {
		if g.nodes[id].Path == "" {
			continue
		}
		step := visit{id: id, score: 90}
		if g.nodes[id].Metadata.Role == "reference" {
			references++
		}
		queue = append(queue, step)
		reached[id] = step
	}
	for head := 0; head < len(queue) && len(reached) < 32; head++ {
		current := queue[head]
		if current.depth >= 2 {
			continue
		}
		for _, edge := range g.adjacent[current.id] {
			old, visited := reached[edge.to]
			if !visited && g.nodes[edge.to].Metadata.Role == "reference" && references >= 10 {
				continue
			}
			score := max(8, current.score*.55+edge.weight)
			if score <= old.score {
				continue
			}
			next := visit{edge.to, score, current.depth + 1}
			if !visited && g.nodes[edge.to].Metadata.Role == "reference" {
				references++
			}
			reached[edge.to] = next
			queue = append(queue, next)
		}
	}
	weights := map[string]float64{}
	depths := map[string]int{}
	related := []Page{}
	for _, id := range sortedKeys(reached) {
		v := reached[id]
		score := v.score / 3
		switch v.depth {
		case 0:
			score = min(36, score)
		case 1:
			score = min(28, score) * .65
			related = append(related, g.nodes[id])
		default:
			score = min(14, score) * .65
		}
		weights[id] = min(8, score)
		depths[id] = v.depth
	}
	return weights, depths, related
}
