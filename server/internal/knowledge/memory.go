package knowledge

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
)

// ErrPageNotFound reports that no current knowledge page matches the logical reference.
var ErrPageNotFound = errors.New("knowledge page not found")

// MemoryChange describes a non-rule knowledge page creation or update for the main conversation feed.
// It carries logical identifiers and redacted user-facing fields, never internal or physical file paths.
type MemoryChange struct {
	Action   string `json:"action"`
	Title    string `json:"title"`
	Summary  string `json:"summary,omitempty"`
	Domain   string `json:"domain,omitempty"`
	Category string `json:"category,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Page     string `json:"page"`
}

// PageView is one knowledge page as the app reader shows it, addressed by its logical reference.
type PageView struct {
	Ref           string `json:"ref"`
	Title         string `json:"title"`
	Summary       string `json:"summary,omitempty"`
	Domain        string `json:"domain,omitempty"`
	Category      string `json:"category,omitempty"`
	Kind          string `json:"kind,omitempty"`
	LastConfirmed string `json:"last_confirmed,omitempty"`
	Text          string `json:"text"`
}

// pageLogicalRef returns an opaque, path-free logical reference for a knowledge page.
func pageLogicalRef(p Page) string {
	if id := strings.TrimSpace(p.Metadata.EntityID); id != "" && validLogicalRef(id) {
		return id
	}
	sum := sha256.Sum256([]byte(p.Path))
	return fmt.Sprintf("page:%x", sum[:6])
}

func validLogicalRef(ref string) bool {
	return ref != "" && !strings.ContainsAny(ref, "/\\\x00") && !strings.Contains(ref, "..")
}

func domainDisplayName(root *os.Root, repoPath, domain string) string {
	if root == nil || strings.TrimSpace(domain) == "" {
		return ""
	}
	domains, err := loadNamed(root, "domains")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(redact(domains[domain].Name, repoPath))
}

func describeMemory(root *os.Root, repoPath string, c Change, changes map[string]update) *MemoryChange {
	if c.rule != nil || c.DryRun || (c.Operation != "upsert" && c.Operation != "patch") || len(c.Paths) != 1 {
		return nil
	}
	name := c.Paths[0]
	u, ok := changes[name]
	if !ok || u.after == nil {
		return nil
	}
	p, err := parsePage(name, string(u.after))
	if err != nil || p.Metadata.Rule != "" {
		return nil
	}
	action := "updated"
	if c.createOnly || u.before == nil {
		action = "added"
	}
	return &MemoryChange{
		Action:   action,
		Title:    strings.TrimSpace(redact(p.Metadata.Title, repoPath)),
		Summary:  strings.TrimSpace(redact(p.Metadata.Summary, repoPath)),
		Domain:   strings.TrimSpace(p.Metadata.Domain),
		Category: domainDisplayName(root, repoPath, p.Metadata.Domain),
		Kind:     strings.TrimSpace(p.Metadata.EntityType),
		Page:     pageLogicalRef(p.Page),
	}
}

// PageView reads a knowledge page by its logical reference, returning redacted content without file paths.
func (e *Engine) PageView(ctx context.Context, ref string) (PageView, error) {
	ref = strings.TrimSpace(ref)
	if !validLogicalRef(ref) {
		return PageView{}, ErrPageNotFound
	}
	var out PageView
	err := e.view(ctx, func(r repo) error {
		pages, err := e.corpus(ctx, r)
		if err != nil {
			return err
		}
		var match *Page
		for i := range pages {
			if strings.HasPrefix(pages[i].Path, "knowledge/") && pageLogicalRef(pages[i]) == ref {
				match = &pages[i]
				break
			}
		}
		if match == nil {
			return ErrPageNotFound
		}
		data, err := r.page(ctx, match.Path)
		if err != nil {
			return err
		}
		parsed, err := parsePage(match.Path, string(data))
		if err != nil {
			return err
		}
		var category string
		if root, err := os.OpenRoot(r.Path); err == nil {
			category = domainDisplayName(root, r.Path, parsed.Metadata.Domain)
			_ = root.Close()
		}
		out = PageView{
			Ref:           ref,
			Title:         strings.TrimSpace(redact(parsed.Metadata.Title, r.Path)),
			Summary:       strings.TrimSpace(redact(parsed.Metadata.Summary, r.Path)),
			Domain:        strings.TrimSpace(parsed.Metadata.Domain),
			Category:      category,
			Kind:          strings.TrimSpace(parsed.Metadata.EntityType),
			LastConfirmed: strings.TrimSpace(parsed.Metadata.LastConfirmed),
			Text:          redact(strings.TrimSpace(parsed.body)+"\n", r.Path),
		}
		return nil
	})
	return out, err
}
