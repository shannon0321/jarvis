package knowledge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Metadata struct {
	Title         string     `yaml:"title"`
	Domain        string     `yaml:"domain"`
	Project       string     `yaml:"project"`
	EntityType    string     `yaml:"entity_type"`
	EntityID      string     `yaml:"entity_id"`
	Role          string     `yaml:"role"`
	Status        string     `yaml:"status"`
	SupersededBy  string     `yaml:"superseded_by"`
	LastConfirmed string     `yaml:"last_confirmed"`
	Summary       string     `yaml:"summary"`
	Aliases       []string   `yaml:"aliases"`
	Topics        []string   `yaml:"topics"`
	Relations     []string   `yaml:"relations"`
	Source        stringList `yaml:"source"`
	// Rule, AppliesTo and Until are the owner's standing rule that a decision page states (rules.go); Said is what
	// proved it theirs, oldest first, which only a proved rule write adds.
	Said      stringList `yaml:"said"`
	Rule      string     `yaml:"rule"`
	AppliesTo stringList `yaml:"applies_to"`
	Until     string     `yaml:"until"`
	Disputed  stringList `yaml:"disputed"`
}

type stringList []string

func (s *stringList) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*s = []string{node.Value}
		return nil
	}
	return node.Decode((*[]string)(s))
}

type Section struct {
	Heading string
	Level   int
	Start   int
	End     int
	Text    string
	Fields  []searchField `json:",omitempty"`
}

type Page struct {
	Path     string
	Metadata Metadata
	Sections []Section
	lexicon  *lexicon
}

type sourcePage struct {
	Page
	body      string
	raw       string
	header    string
	bodyStart int
}

func splitFrontmatter(text string) (string, string, int, error) {
	lines := strings.Split(text, "\n")
	if strings.TrimSuffix(lines[0], "\r") != "---" {
		return "", text, 0, nil
	}
	for i, line := range lines[1:] {
		marker := strings.TrimSuffix(line, "\r")
		if marker == "---" || marker == "..." {
			return strings.Join(lines[1:i+1], "\n"), strings.Join(lines[i+2:], "\n"), i + 2, nil
		}
	}
	return "", "", 0, errors.New("unclosed knowledge frontmatter")
}

func parsePage(name, raw string) (sourcePage, error) {
	header, body, offset, err := splitFrontmatter(raw)
	if err != nil {
		return sourcePage{}, err
	}
	var meta Metadata
	if err := yaml.Unmarshal([]byte(header), &meta); err != nil {
		return sourcePage{}, errors.New("invalid knowledge frontmatter")
	}
	meta.Aliases = normalizedMetadataList(meta.Aliases)
	meta.Topics = normalizedMetadataList(meta.Topics)
	meta.Relations = normalizedMetadataList(meta.Relations)
	meta.Source = normalizedMetadataList(meta.Source)
	meta.AppliesTo = normalizedMetadataList(meta.AppliesTo)
	meta.Disputed = normalizedMetadataList(meta.Disputed)
	meta.Said = normalizedMetadataList(meta.Said)
	meta.Rule = strings.TrimSpace(meta.Rule)
	sections := splitSections(body, offset)
	if meta.Title == "" {
		for _, section := range sections {
			if section.Level == 1 {
				meta.Title = section.Heading
				break
			}
		}
	}
	if meta.Title == "" {
		meta.Title = strings.TrimSuffix(path.Base(name), path.Ext(name))
	}
	if meta.EntityType != "" && meta.EntityType != "index" && meta.EntityID == "" {
		meta.EntityID = meta.EntityType + ":" + strings.TrimSuffix(path.Base(name), path.Ext(name))
	}
	if meta.Role == "" {
		meta.Role = meta.EntityType
	}
	if meta.Status == "" {
		meta.Status = "current"
	}
	if isCache(name) {
		meta.EntityID, meta.EntityType, meta.Role = "", "", ""
		fields, err := pageMetadata(header)
		if err != nil {
			return sourcePage{}, err
		}
		for _, field := range curatorFields {
			v := fields[field]
			if v == nil || v == "" {
				continue
			}
			switch values := v.(type) {
			case []any:
				if len(values) == 0 {
					continue
				}
			}
			meta.EntityType, meta.Role = "feishu_doc", "reference"
			if token, ok := fields["token"].(string); ok && token != "" {
				meta.EntityID = "feishu:" + token
			}
			break
		}
	}
	return sourcePage{Page: Page{Path: name, Metadata: meta, Sections: sections}, body: body, raw: raw, header: header, bodyStart: offset}, nil
}

func normalizedMetadataList(values []string) []string {
	if values == nil {
		return nil
	}
	result := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !slices.Contains(result, value) {
			result = append(result, value)
		}
	}
	return result
}

func splitSections(body string, offset int) []Section {
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	sections := make([]Section, 0)
	start := 0
	var heading string
	var level int
	var fence byte
	var fenceWidth int
	appendSection := func(end int) {
		if end > start {
			text := strings.Join(lines[start:end], "\n")
			if strings.TrimSpace(text) != "" {
				sections = append(sections, Section{Heading: heading, Level: level, Start: start + offset + 1, End: end + offset, Text: text})
			}
		}
	}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			markerEnd := 1
			for markerEnd < len(trimmed) && trimmed[markerEnd] == trimmed[0] {
				markerEnd++
			}
			if markerEnd >= 3 {
				if fence == 0 {
					fence, fenceWidth = trimmed[0], markerEnd
				} else if trimmed[0] == fence && markerEnd >= fenceWidth && strings.TrimSpace(trimmed[markerEnd:]) == "" {
					fence = 0
				}
			}
		}
		if fence != 0 {
			continue
		}
		n := len(line) - len(strings.TrimLeft(line, "#"))
		if n > 0 && n <= 6 && len(line) > n && (line[n] == ' ' || line[n] == '\t') {
			appendSection(i)
			start, level, heading = i, n, strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line[n:]), "#"))
		}
	}
	appendSection(len(lines))
	return sections
}

func isCache(name string) bool { return strings.HasPrefix(name, "docs/feishu/documents/") }

func pagePath(name string) bool {
	return fs.ValidPath(name) && !strings.Contains(name, "\\") && strings.HasSuffix(name, ".md") &&
		(name == "profile.md" || strings.HasPrefix(name, "knowledge/") || isCache(name))
}

func readPage(root *os.Root, name string) ([]byte, error) {
	if !pagePath(name) {
		return nil, errors.New("expected a repository-relative knowledge Markdown path")
	}
	if err := checkParents(root, name); err != nil {
		return nil, err
	}
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("knowledge document does not exist or is not a regular file")
	}
	raw, err := root.ReadFile(name)
	if err != nil {
		return nil, errors.New("could not read knowledge document")
	}
	return raw, nil
}

func checkParents(root *os.Root, name string) error {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		info, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return errors.New("knowledge paths cannot traverse links or non-directories")
		}
	}
	return nil
}

// corpus is the checkout's pages, from the index where it still holds.
func (e *Engine) corpus(ctx context.Context, r repo) ([]Page, error) {
	snapshot, err := e.indexed(ctx, r)
	return snapshot.pages, err
}

func corpusDirectory(name string) bool {
	return name == "." || name == "knowledge" || strings.HasPrefix(name, "knowledge/") ||
		name == "docs" || name == "docs/feishu" || name == "docs/feishu/documents" || isCache(name)
}

func redactPage(p Page, root string) Page {
	for _, field := range []*string{&p.Metadata.Title, &p.Metadata.Summary, &p.Metadata.Domain, &p.Metadata.Project,
		&p.Metadata.EntityID, &p.Metadata.EntityType, &p.Metadata.Role, &p.Metadata.Status, &p.Metadata.LastConfirmed, &p.Metadata.SupersededBy,
		&p.Metadata.Rule, &p.Metadata.Until} {
		*field = redact(*field, root)
	}
	for _, list := range [][]string{p.Metadata.Aliases, p.Metadata.Topics, p.Metadata.Relations, p.Metadata.Source,
		p.Metadata.AppliesTo, p.Metadata.Disputed, p.Metadata.Said} {
		for i := range list {
			list[i] = redact(list[i], root)
		}
	}
	for i := range p.Sections {
		p.Sections[i].Heading = redact(p.Sections[i].Heading, root)
		p.Sections[i].Text = redact(p.Sections[i].Text, root)
	}
	return p
}

func (e *Engine) Status(ctx context.Context) (Status, error) {
	var status Status
	if _, err := os.Lstat(filepath.Join(e.state, "store.json")); errors.Is(err, os.ErrNotExist) {
		status.Sync = "unmounted"
		return status, nil
	}
	err := e.view(ctx, func(r repo) error {
		status = Status{Mode: r.Mode, Mounted: true, GitRepo: true, Branch: r.Branch, Sync: "local", Revision: storeRevision(r.Store)}
		if r.Mode == "remote" {
			if err := r.checkRemote(ctx); err != nil {
				status.Sync = "remote_mismatch"
			} else if out, err := r.call(ctx, "rev-list", "--left-right", "--count", "HEAD...refs/remotes/"+r.Remote+"/"+r.Branch); err != nil {
				status.Sync = "unknown"
			} else if counts := strings.Fields(out); len(counts) == 2 {
				switch {
				case counts[0] != "0" && counts[1] != "0":
					status.Sync = "diverged"
				case counts[0] != "0":
					status.Sync = "ahead"
				case counts[1] != "0":
					status.Sync = "behind"
				default:
					status.Sync = "up_to_date"
				}
			}
		}
		// A writer at work makes the checkout dirty for a moment; that is no state to report.
		if _, err := r.stable(func() error {
			if r.clean(ctx) != nil {
				status.Sync = "dirty"
			}
			return nil
		}); err != nil {
			return err
		}
		pages, err := e.corpus(ctx, r)
		if err != nil {
			return err
		}
		status.Documents = len(pages)
		for _, p := range pages {
			status.Chunks += len(p.Sections)
		}
		return nil
	})
	return status, err
}

func (e *Engine) Read(ctx context.Context, name, section string, raw, outline bool) (string, error) {
	page, err := e.readDocument(ctx, name, section, raw, outline)
	return page.Text, err
}

// page is a page as the last complete version has it.
func (r repo) page(ctx context.Context, name string) ([]byte, error) {
	if !pagePath(name) {
		return nil, errors.New("expected a repository-relative knowledge Markdown path")
	}
	data, err := r.committed(ctx, name, func() ([]byte, error) {
		return r.checkoutPage(name)
	})
	if err == nil && data == nil {
		err = errors.New("knowledge document does not exist or is not a regular file")
	}
	return data, err
}

func (r repo) checkoutPage(name string) ([]byte, error) {
	root, err := os.OpenRoot(r.Path)
	if err != nil {
		return nil, errors.New("could not open knowledge checkout")
	}
	defer root.Close()
	return readPage(root, name)
}

// PageSummary is a current page's catalog metadata: its repo-relative path, logical entity ID, and title.
type PageSummary struct {
	Path  string
	ID    string
	Title string
}

// CurrentPages returns metadata for every current knowledge/ page in the store, keyed by path.
func (e *Engine) CurrentPages(ctx context.Context) (map[string]PageSummary, error) {
	out := map[string]PageSummary{}
	err := e.view(ctx, func(r repo) error {
		pages, err := e.corpus(ctx, r)
		if err != nil {
			return err
		}
		for _, p := range pages {
			if !strings.HasPrefix(p.Path, "knowledge/") || p.Metadata.Status != "current" {
				continue
			}
			out[p.Path] = PageSummary{
				Path:  p.Path,
				ID:    pageLogicalRef(p),
				Title: strings.TrimSpace(redact(p.Metadata.Title, r.Path)),
			}
		}
		return nil
	})
	return out, err
}

// isEntityRef reports whether ref is an entity ID shorthand (e.g. "runbook:persona_testing").
func isEntityRef(ref string) bool {
	kind, slug, ok := strings.Cut(ref, ":")
	return ok && kind != "" && slug != "" && validLogicalRef(ref) && !strings.Contains(ref, "@")
}

func resolveEntityPath(pages []Page, ref string) (string, bool) {
	fallback := ""
	for _, p := range pages {
		if !strings.HasPrefix(p.Path, "knowledge/") {
			continue
		}
		if p.Metadata.EntityID == ref || pageLogicalRef(p) == ref {
			if p.Metadata.Status == "current" {
				return p.Path, true
			}
			if fallback == "" {
				fallback = p.Path
			}
		}
	}
	return fallback, fallback != ""
}

type documentSource struct {
	name        string
	data        []byte
	pinnedPages []Page // validated under the checkout lock that covered the file read
}

func (e *Engine) readDocumentSource(ctx context.Context, r repo, name string) (documentSource, error) {
	if !pagePath(name) && isEntityRef(name) {
		snapshot, release, err := e.pinSnapshot(ctx, r)
		if err != nil {
			return documentSource{}, err
		}
		if release != nil {
			defer release()
		}
		resolved, ok := resolveEntityPath(snapshot.pages, name)
		if !ok {
			return documentSource{}, fmt.Errorf("%w: %s", ErrPageNotFound, name)
		}
		name = resolved
		if release != nil {
			data, err := r.checkoutPage(name)
			return documentSource{name, data, snapshot.pages}, err
		}
	}
	data, err := r.page(ctx, name)
	return documentSource{name: name, data: data}, err
}

func (e *Engine) readDocument(ctx context.Context, name, section string, raw, outline bool) (Document, error) {
	var doc Document
	err := e.view(ctx, func(r repo) error {
		source, err := e.readDocumentSource(ctx, r, name)
		if err != nil {
			return err
		}
		doc.Ref = revision(r.Store, source.name, source.data)
		if raw {
			doc.Text = redact(string(source.data), r.Path)
			return nil
		}
		// Share only the rendering of identical bytes. Name and freshness checks
		// depend on live checkouts and the caller's clock.
		key := doc.Ref + "\x00" + strconv.FormatBool(outline) + section
		value, err, _ := e.documents.Do(key, func() (any, error) {
			return r.renderDocument(doc, source.name, source.data, section, outline)
		})
		if err != nil {
			return err
		}
		rendered := value.(renderedDocument)
		doc = rendered.doc
		if !outline {
			nc := e.checkDocumentNames(ctx, r, rendered.page, source.pinnedPages)
			check, needsUpdate := formatCheck(rendered.page, nc, e.now())
			doc.Check = redact(check, r.Path)
			doc.NeedsUpdate = needsUpdate
		}
		return nil
	})
	return doc, err
}

type renderedDocument struct {
	doc  Document
	page sourcePage
}

func (r repo) renderDocument(doc Document, name string, data []byte, section string, outline bool) (renderedDocument, error) {
	p, err := parsePage(name, string(data))
	if err != nil {
		return renderedDocument{}, err
	}
	doc.Outline = redact(formatOutline(p), r.Path)
	switch {
	case outline:
		doc.Text = doc.Outline
	case section != "":
		doc.Text, err = readSection(p.Sections, section)
	default:
		doc.Summary = redact(p.Metadata.Summary, r.Path)
		doc.Text = strings.TrimSpace(p.body) + "\n"
	}
	doc.Text = redact(doc.Text, r.Path)
	return renderedDocument{doc, p}, err
}

func (e *Engine) checkDocumentNames(ctx context.Context, r repo, p sourcePage, pages []Page) NameCheck {
	if p.Metadata.Status != "current" || p.Metadata.EntityType == "incident" {
		return NameCheck{}
	}
	if len(e.loadRawCheckouts(false)) == 0 {
		return NameCheck{}
	}
	// An unpinned lookup may have resolved the path before a writer committed.
	if pages == nil {
		var err error
		pages, err = e.corpus(ctx, r)
		if err != nil {
			return NameCheck{}
		}
	}
	ns := e.newNameSession(pages, false, false)
	return ns.checkPage(ctx, p.Page, p.body)
}

// findSection is the section under heading, with the ones below it.
func findSection(sections []Section, heading string) ([]Section, error) {
	first, count := 0, 0
	var known []string
	for i, s := range sections {
		if s.Heading == heading {
			first = i
			count++
		}
		if s.Level > 0 {
			known = append(known, strconv.Quote(s.Heading))
		}
	}
	switch {
	case count == 0:
		return nil, fmt.Errorf("no section %q; the page has: %s", heading, snippet(redact(strings.Join(known, " | "), ""), 0, 600))
	case count > 1:
		return nil, fmt.Errorf("%d sections are called %q; use the section around it, or edit by old and new text", count, heading)
	}
	end := first + 1
	for end < len(sections) && sections[end].Level > sections[first].Level {
		end++
	}
	return sections[first:end], nil
}

func readSection(sections []Section, heading string) (string, error) {
	found, err := findSection(sections, heading)
	if err != nil {
		return "", err
	}
	var text []string
	for _, s := range found {
		text = append(text, s.Text)
	}
	return strings.TrimSpace(strings.Join(text, "\n")) + "\n", nil
}

func flags(p Page, now time.Time) []string {
	m := p.Metadata
	out := []string{}
	if freshness(p, now) {
		out = append(out, "STALE")
	}
	if m.Status == "deprecated" || m.Status == "superseded" {
		out = append(out, strings.ToUpper(m.Status))
	}
	return out
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
