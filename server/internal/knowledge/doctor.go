package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type Finding struct {
	Code string `json:"code"`
	Path string `json:"path,omitempty"`
}

type Completion struct {
	Complete       bool      `json:"complete"`
	ScopedWarnings []Finding `json:"scoped_warnings"`
}

type DoctorReport struct {
	Errors      []Finding          `json:"errors"`
	Warnings    []Finding          `json:"warnings"`
	Completion  Completion         `json:"completion"`
	Documents   int                `json:"documents"`
	Domains     int                `json:"domains"`
	Projects    int                `json:"projects"`
	Entities    int                `json:"entities"`
	Relations   int                `json:"relations"`
	Summary     map[string]int     `json:"summary"`
	Publication publicationSummary `json:"publication"`
}

func (e *Engine) Doctor(ctx context.Context, scopes []string) (DoctorReport, error) {
	report := DoctorReport{Errors: []Finding{}, Warnings: []Finding{}, Completion: Completion{ScopedWarnings: []Finding{}}}
	for _, name := range scopes {
		if !pagePath(name) {
			return report, errors.New("doctor scopes must be repository-relative knowledge pages")
		}
	}
	err := e.diagnose(ctx, func(r repo) error {
		pages, err := e.corpus(ctx, r)
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(r.Path)
		if err != nil {
			return errors.New("could not open knowledge checkout")
		}
		defer root.Close()
		report.Documents = len(pages)
		if known, err := registryOverview(root); err == nil {
			report.Domains, report.Projects = len(known.Domains), len(known.Projects)
		}
		report.Publication = publicationStatus(ctx, r)
		if report.Publication.Dirty {
			report.Errors = append(report.Errors, Finding{Code: "checkout_not_clean"})
		}
		ids := map[string]bool{}
		aliases := map[string]string{}
		seen := map[string]bool{}
		now := e.now()
		if changes, err := rebuildPlan(root, pages); err != nil {
			report.Errors = append(report.Errors, Finding{Code: "registry_invalid"})
		} else {
			for _, name := range sortedKeys(changes) {
				report.Errors = append(report.Errors, Finding{Code: "registry_drift", Path: name})
			}
		}
		for _, p := range pages {
			seen[p.Path] = true
			if p.Path == "profile.md" {
				continue
			}
			raw, err := readPage(root, p.Path)
			if err != nil {
				return err
			}
			if text := string(raw); redact(text, r.Path) != text {
				report.Errors = append(report.Errors, Finding{Code: "sensitive_content", Path: p.Path})
			}
			m := p.Metadata
			if ids[m.EntityID] {
				report.Errors = append(report.Errors, Finding{Code: "duplicate_entity_id", Path: p.Path})
			}
			if m.EntityID != "" {
				ids[m.EntityID] = true
			}
			if !strings.HasPrefix(p.Path, "knowledge/") {
				continue
			}
			for _, alias := range m.Aliases {
				key := strings.ToLower(strings.Join(strings.Fields(alias), " "))
				if other := aliases[key]; key == "" || utf8.RuneCountInString(alias) > aliasLimit || other != "" && other != p.Path {
					report.Errors = append(report.Errors, Finding{Code: "invalid_alias", Path: p.Path})
				}
				aliases[key] = p.Path
			}
			if len(raw) > pageLimit {
				report.Errors = append(report.Errors, Finding{Code: "document_too_large", Path: p.Path})
			}
			report.Warnings = append(report.Warnings, pageWarnings(p, now)...)
		}
		for _, p := range pages {
			if !strings.HasPrefix(p.Path, "knowledge/") {
				continue
			}
			m := p.Metadata
			if m.Status == "superseded" && (!ids[m.SupersededBy] || m.EntityID == m.SupersededBy) {
				report.Errors = append(report.Errors, Finding{Code: "missing_replacement", Path: p.Path})
			}
			for _, edge := range m.Relations {
				from, verb, to := parseRelation(m.EntityID, edge)
				if !ids[from] || !ids[to] || relationKinds()[verb] == "" {
					report.Errors = append(report.Errors, Finding{Code: "invalid_relation", Path: p.Path})
				}
			}
		}
		report.Entities = len(ids)
		unique := map[[3]string]bool{}
		for _, page := range pages {
			if page.Metadata.EntityID == "" {
				continue
			}
			for _, edge := range page.Metadata.Relations {
				source, verb, destination := parseRelation(page.Metadata.EntityID, edge)
				if verb != "" {
					unique[[3]string{source, verb, destination}] = true
				}
			}
		}
		report.Relations = len(unique)
		for _, scope := range scopes {
			if !seen[scope] {
				return errors.New("a doctor scope is missing from the index")
			}
		}
		for _, issue := range report.Warnings {
			if slices.Contains(scopes, issue.Path) {
				report.Completion.ScopedWarnings = append(report.Completion.ScopedWarnings, issue)
			}
		}
		report.Completion.Complete = len(report.Errors) == 0 && len(report.Completion.ScopedWarnings) == 0
		return nil
	})
	report.Summary = map[string]int{"errors": len(report.Errors), "warnings": len(report.Warnings)}
	return report, err
}

type publicationSummary struct {
	Ahead    int    `json:"ahead"`
	Behind   int    `json:"behind"`
	Dirty    bool   `json:"dirty"`
	Upstream string `json:"upstream"`
}

func publicationStatus(ctx context.Context, r repo) publicationSummary {
	status := publicationSummary{Dirty: r.clean(ctx) != nil}
	if r.Mode == "remote" {
		ranking, err := r.call(ctx, "rev-list", "--left-right", "--count", "HEAD...refs/remotes/"+r.Remote+"/"+r.Branch)
		if err == nil {
			_, _ = fmt.Sscan(ranking, &status.Ahead, &status.Behind)
			status.Upstream = r.Remote + "/" + r.Branch
		}
	}
	return status
}

func pageWarnings(p Page, now time.Time) []Finding {
	var warnings []Finding
	m := p.Metadata
	if m.Status == "current" {
		if han, latin := languages(m.Summary); !han || !latin {
			warnings = append(warnings, Finding{Code: "summary_language", Path: p.Path})
		}
		if m.EntityType != "index" && !hasEvidence(p.Sections) {
			warnings = append(warnings, Finding{Code: "missing_evidence", Path: p.Path})
		}
		if freshness(m, now) {
			warnings = append(warnings, Finding{Code: "stale", Path: p.Path})
		}
	}
	return warnings
}
