package knowledge

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type BenchmarkOptions struct {
	IncludeRanks bool
	Top          int
	Recall       bool
	FixtureDir   string
}

type BenchmarkResult struct {
	RetrievalMode    string             `json:"retrieval_mode"`
	ExactRecallAt    map[string]float64 `json:"exact_recall_at"`
	AcceptableHitAt  map[string]float64 `json:"acceptable_hit_at"`
	DistinctDocsTop5 float64            `json:"distinct_docs_top5"`
	exactAt          map[int]int
	acceptableAt     map[int]int
	acceptableCases  int
	CaseRanks        []CaseRank         `json:"case_ranks,omitempty"`
	RecallAt         map[string]float64 `json:"recall_at"`
	at               map[int]int
	Cases            int     `json:"case_count"`
	Top              int     `json:"top"`
	FirstHits        int     `json:"top_1_hits"`
	TopHits          int     `json:"top_k_hits"`
	Expected         int     `json:"expected_paths"`
	Matched          int     `json:"matched_paths"`
	Recall           float64 `json:"recall_at_k"`
	MRR              float64 `json:"mrr"`
}

type CaseRank struct {
	ID   string `json:"id"`
	Rank int    `json:"rank"`
}

type benchmarkCase struct {
	ID          string   `yaml:"id"`
	Query       string   `yaml:"query"`
	Expected    []string `yaml:"expected_paths"`
	Acceptable  []string `yaml:"acceptable_paths"`
	EntityTypes []string `yaml:"entity_types"`
	Roles       []string `yaml:"roles"`
	Excluded    []string `yaml:"exclude_paths"`
}

func (e *Engine) Benchmark(ctx context.Context, opts BenchmarkOptions) (BenchmarkResult, error) {
	report := BenchmarkResult{Top: opts.Top, RetrievalMode: "lexical", at: map[int]int{},
		RecallAt: map[string]float64{}, ExactRecallAt: map[string]float64{}, AcceptableHitAt: map[string]float64{},
		exactAt: map[int]int{}, acceptableAt: map[int]int{}}
	if opts.Top < 1 || opts.Recall == (opts.FixtureDir != "") {
		return report, errors.New("benchmark needs a fixture directory or --recall, and a positive limit")
	}
	err := e.view(ctx, func(r repo) error {
		var cases []benchmarkCase
		var corpus searchSnapshot
		if err := r.quiet(func() error {
			dir := opts.FixtureDir
			if opts.Recall {
				dir = filepath.Join(r.Path, "benchmarks", "recall")
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				return errors.New("could not open benchmark fixtures")
			}
			defer root.Close()
			if cases, err = loadBenchmarkCases(root); err != nil {
				return err
			}
			corpus, err = e.indexed(ctx, r)
			return err
		}); err != nil {
			return err
		}
		for _, c := range cases {
			if err := ctx.Err(); err != nil {
				return err
			}
			result := corpus.ranker().rank(c.Query, SearchOptions{Top: opts.Top, Debug: true,
				Filter: Filter{EntityTypes: c.EntityTypes, Roles: c.Roles, Excluded: c.Excluded}}, e.now())
			rank := report.addCase(c, result.Scored)
			report.addChannels(c, result, rank)
			if opts.IncludeRanks {
				report.CaseRanks = append(report.CaseRanks, CaseRank{ID: c.ID, Rank: rank})
			}
		}
		if report.Expected > 0 {
			report.Recall = float64(report.Matched) / float64(report.Expected)
			for _, k := range []int{1, 5, 10} {
				if k <= opts.Top {
					report.RecallAt["@"+strconv.Itoa(k)] = float64(report.at[k]) / float64(report.Expected)
				}
			}
		}
		for _, k := range []int{1, 5, 10} {
			if k > opts.Top {
				continue
			}
			key := "@" + strconv.Itoa(k)
			if report.Expected > 0 {
				report.ExactRecallAt[key] = float64(report.exactAt[k]) / float64(report.Expected)
			}
			if report.acceptableCases > 0 {
				report.AcceptableHitAt[key] = float64(report.acceptableAt[k]) / float64(report.acceptableCases)
			}
		}
		report.MRR /= float64(report.Cases)
		report.DistinctDocsTop5 /= float64(report.Cases)
		return nil
	})
	return report, err
}

func (r *BenchmarkResult) addCase(c benchmarkCase, hits []ScoredHit) int {
	r.Cases++
	r.Expected += len(c.Expected)
	for _, target := range c.Expected {
		for rank, hit := range hits {
			if pathJudgment(hit.Path, target) {
				r.Matched++
				for _, k := range []int{1, 5, 10} {
					if rank < k {
						r.at[k]++
					}
				}
				break
			}
		}
	}
	judgments := append(slices.Clone(c.Expected), c.Acceptable...)
	for i, h := range hits {
		if slices.ContainsFunc(judgments, func(target string) bool { return pathJudgment(h.Path, target) }) {
			if i == 0 {
				r.FirstHits++
			}
			r.TopHits++
			r.MRR += 1 / float64(i+1)
			return i + 1
		}
	}
	return 0
}

func (r *BenchmarkResult) addChannels(c benchmarkCase, result SearchResult, rank int) {
	unique := map[string]bool{}
	for _, hit := range result.Scored[:min(5, len(result.Scored))] {
		unique[strings.ToLower(hit.Path)] = true
	}
	r.DistinctDocsTop5 += float64(len(unique))
	if len(c.Expected)+len(c.Acceptable) > 0 {
		r.acceptableCases++
		for _, k := range []int{1, 5, 10} {
			if rank > 0 && rank <= k {
				r.acceptableAt[k]++
			}
		}
	}
	for _, target := range c.Expected {
		for i, hit := range result.Exact[:min(10, len(result.Exact))] {
			if pathJudgment(hit.Path, target) {
				for _, k := range []int{1, 5, 10} {
					if i < k {
						r.exactAt[k]++
					}
				}
				break
			}
		}
	}
}

func pathJudgment(path, target string) bool {
	return target != "" && strings.Contains(strings.ToLower(path), strings.ToLower(target))
}

func loadBenchmarkCases(root *os.Root) ([]benchmarkCase, error) {
	var cases []benchmarkCase
	read := func(name string) error {
		data, err := root.ReadFile(name)
		if err != nil {
			return errors.New("could not read benchmark fixture")
		}
		var envelope struct {
			Defaults map[string]any   `yaml:"defaults"`
			Cases    []map[string]any `yaml:"cases"`
		}
		if err := yaml.Unmarshal(data, &envelope); err != nil {
			if err := yaml.Unmarshal(data, &envelope.Cases); err != nil {
				return errors.New("benchmark fixture must contain a case list")
			}
		}
		for _, fields := range envelope.Cases {
			for key, value := range envelope.Defaults {
				if _, present := fields[key]; !present {
					fields[key] = value
				}
			}
			for _, key := range []string{"expected_paths", "acceptable_paths", "entity_types", "roles", "exclude_paths"} {
				if scalar, ok := fields[key].(string); ok {
					fields[key] = []string{scalar}
				}
			}
			form, err := yaml.Marshal(fields)
			var c benchmarkCase
			if err != nil || yaml.Unmarshal(form, &c) != nil || c.ID == "" || c.Query == "" {
				return errors.New("invalid benchmark case")
			}
			cases = append(cases, c)
		}
		return nil
	}
	for _, name := range []string{"cases.yaml", "cases.yml", "cases.json"} {
		if info, err := root.Lstat(name); err == nil && info.Mode().IsRegular() {
			if err := read(name); err != nil {
				return nil, err
			}
			break
		}
	}
	err := fs.WalkDir(root.FS(), "cases", func(name string, item fs.DirEntry, err error) error {
		if err != nil {
			if name == "cases" && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return errors.New("could not scan benchmark fixtures")
		}
		if !item.Type().IsRegular() || !slices.Contains([]string{".yaml", ".yml", ".json"}, filepath.Ext(name)) {
			return nil
		}
		return read(name)
	})
	if err != nil {
		return nil, err
	}
	if len(cases) == 0 {
		return nil, errors.New("no benchmark cases found")
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.ID] {
			return nil, errors.New("duplicate benchmark case ID")
		}
		seen[c.ID] = true
	}
	return cases, nil
}
