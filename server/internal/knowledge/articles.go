package knowledge

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var (
	ErrRevision      = errors.New("revision_conflict: read the current page before editing")
	ErrAlreadyExists = errors.New("already_exists: read the page and patch it instead")
)

// Document.Ref binds edits and continuations to the exact bytes read. Check comes first so a reader
// sees freshness and dispute state before the content. Summary is what a search shows of the page;
// its writers have to see it to keep it true.
type Document struct {
	Ref         string `json:"ref"`
	Check       string `json:"check,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Text        string `json:"text"`
	Outline     string `json:"outline,omitempty"`
	Cursor      string `json:"cursor,omitempty"`
	NeedsUpdate bool   `json:"-"` // true when read exposed missing code names, date-staleness, or disputes
}

func revision(store Store, name string, data []byte) string {
	h := sha256.New()
	h.Write([]byte(storeRevision(store)))
	h.Write([]byte(name + "\x00"))
	h.Write(data)
	return fmt.Sprintf("%s@%x", name, h.Sum(nil))
}

func (e *Engine) Mounted() bool {
	info, err := os.Lstat(filepath.Join(e.state, "store.json"))
	return err == nil && info.Mode().IsRegular()
}

func (e *Engine) Document(ctx context.Context, ref, section string) (Document, error) {
	ref = strings.TrimSpace(ref)
	name := ref
	if i := strings.LastIndex(ref, "@"); i >= 0 && !pagePath(ref) {
		name = ref[:i]
	}
	doc, err := e.readDocument(ctx, name, section, false, false)
	if err != nil {
		return Document{}, err
	}
	if ref != name && ref != doc.Ref {
		return Document{}, ErrRevision
	}
	return doc, nil
}

type Article struct {
	Markdown  string     `json:"markdown"`
	Questions []string   `json:"questions"`
	Kind      string     `json:"kind,omitempty"`
	Domain    string     `json:"domain,omitempty"`
	Preview   bool       `json:"preview,omitempty"`
	Rule      *RuleWrite `json:"-"` // the owner's rule the page states, proved by the caller
}

func (e *Engine) Create(ctx context.Context, a Article, source string) (ChangeResult, error) {
	if a.Kind == "" {
		a.Kind = "qa"
		if a.Rule != nil {
			a.Kind = "decision"
		}
	}
	if kind, ok := kinds()[a.Kind]; !ok || kind.Role == "reference" || a.Kind == "index" {
		return ChangeResult{}, errors.New("invalid authored knowledge kind")
	}
	if a.Rule != nil && a.Kind != "decision" {
		return ChangeResult{}, errors.New("a rule lives on a decision page of its own: leave out kind, or give decision")
	}
	body := strings.TrimSpace(strings.ReplaceAll(a.Markdown, "\r\n", "\n")) + "\n"
	if a.Rule != nil { // what proves the rule is the page's evidence
		line := "- " + e.now().UTC().Format(time.DateOnly) + " " + ownerKind + " " + strings.Join(strings.Fields(a.Rule.Proof), " ")
		proved, err := addSection(body, evidenceHeading(splitSections(body, 0)), "", line)
		if err != nil {
			return ChangeResult{}, err
		}
		body = strings.TrimSpace(proved) + "\n"
	}
	title, rest, _ := strings.Cut(body, "\n")
	title, ok := strings.CutPrefix(title, "# ")
	title = strings.TrimSpace(title)
	summary, _, _ := strings.Cut(strings.TrimSpace(rest), "\n\n")
	summary = strings.Join(strings.Fields(summary), " ")
	if !ok || title == "" || summary == "" || strings.HasPrefix(summary, "#") {
		return ChangeResult{}, errors.New("provide a title and a bilingual summary paragraph")
	}
	date, sourceKind, err := articleEvidence(splitSections(body, 0), e.now())
	if err != nil {
		return ChangeResult{}, err
	}
	date = max(date, confirmed(splitSections(body, 0), e.now()))
	slug := strings.Trim(registrySlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(slug) > 72 {
		slug = slug[:72]
	}
	if slug == "" {
		sum := sha256.Sum256([]byte(title))
		slug = fmt.Sprintf("page-%x", sum)
		if a.Rule != nil {
			slug = fmt.Sprintf("rule-%x", sum[:4]) // a hand-out names the page
		}
	}
	name := path.Join("knowledge/entities", entityFolder(a.Kind), slug+".md")
	change := Change{Operation: "upsert", Paths: []string{name}, Body: &body, Verify: a.Questions, createOnly: true, source: source, DryRun: a.Preview,
		Message: "knowledge: create " + a.Kind + " article",
		Set:     map[string]string{"title": title, "summary": summary, "last_confirmed": date, "domain": strings.TrimSpace(a.Domain), "entity_type": a.Kind},
		Add:     map[string][]string{"source": {sourceKind}, "topics": terms(title + " " + summary)}}
	if a.Rule != nil {
		change.rule, change.owner, change.Message = a.Rule, true, "knowledge: the owner set a rule"
		if sourceKind != ownerKind {
			change.Add["source"] = append(change.Add["source"], ownerKind)
		}
	}
	return e.Change(ctx, change)
}

// evidenceLines is each line of a page's evidence, and whether the page has any.
func evidenceLines(sections []Section) (lines []string, found bool) {
	inEvidence := false
	for _, section := range sections {
		if section.Level <= 2 {
			inEvidence = isEvidence(section)
		}
		if inEvidence {
			_, text, _ := strings.Cut(section.Text, "\n")
			lines, found = append(lines, strings.Split(text, "\n")...), true
		}
	}
	return lines, found
}

// passed reports whether the day has begun somewhere: a writer may be ahead of UTC.
func passed(day, now time.Time) bool { return !day.After(now.Add(14 * time.Hour)) }

// evidenceFields is a line of evidence taken apart: its day, its source kind and the facts.
func evidenceFields(line string) []string {
	fields := strings.FieldsFunc(line, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",|:;—，：；", r) // i18n-ignore: Markdown separators
	})
	return slices.DeleteFunc(fields, func(field string) bool {
		return strings.Trim(field, "`*_+-") == ""
	})
}

// confirmed is the latest day a line of the evidence begins with, or empty. What was imported
// still waits to be confirmed.
func confirmed(sections []Section, now time.Time) string {
	latest := ""
	lines, _ := evidenceLines(sections)
	for _, line := range lines {
		fields := evidenceFields(line)
		if len(fields) == 0 || len(fields) > 1 && unmarkEvidenceField(fields[1]) == "migrated" {
			continue
		}
		date := strings.TrimLeft(fields[0], "`*_([")
		date = date[:min(len(date), len(time.DateOnly))]
		if day, err := time.Parse(time.DateOnly, date); err == nil && passed(day, now) {
			latest = max(latest, date)
		}
	}
	return latest
}

func articleEvidence(sections []Section, now time.Time) (string, string, error) {
	kinds := evidenceKinds()
	// Report the first missing field of the most complete evidence entry.
	matched := -1
	lines, found := evidenceLines(sections)
	if found {
		matched = 0
	}
	for _, line := range lines {
		fields := evidenceFields(line)
		if len(fields) == 0 {
			continue
		}
		date := unmarkEvidenceField(fields[0])
		verified, err := time.Parse(time.DateOnly, date)
		if err != nil || !passed(verified, now) {
			continue
		}
		matched = max(matched, 1)
		if len(fields) < 2 {
			continue
		}
		kind := unmarkEvidenceField(fields[1])
		if kinds[kind] == "" || kind == "migrated" {
			continue
		}
		if len(fields) > 2 {
			return date, kind, nil
		}
		matched = 2
	}
	problems := [...]string{
		"Include a ## Evidence section.",
		"Evidence needs a valid YYYY-MM-DD date that is not in the future.",
		"Evidence needs a verified source kind (doc, code, test, command, live_test or user_confirmed).",
		"Evidence needs supporting facts after the source kind.",
	}
	return "", "", errors.New(problems[matched+1] + "\nExample: - 2026-01-01 test Checked the pressure.")
}

func unmarkEvidenceField(field string) string {
	for _, marker := range []string{"`", "**", "__"} {
		text, opened := strings.CutPrefix(field, marker)
		if text, closed := strings.CutSuffix(text, marker); opened && closed {
			return text
		}
	}
	return field
}

// validEvidenceSet returns normalized lines in ## Evidence that carry a valid non-future date,
// verified non-migrated source kind, and supporting facts.
func validEvidenceSet(sections []Section, now time.Time) map[string]bool {
	kinds := evidenceKinds()
	out := map[string]bool{}
	lines, _ := evidenceLines(sections)
	for _, line := range lines {
		fields := evidenceFields(line)
		if len(fields) < 3 {
			continue
		}
		date := unmarkEvidenceField(fields[0])
		verified, err := time.Parse(time.DateOnly, date)
		if err != nil || !passed(verified, now) {
			continue
		}
		kind := unmarkEvidenceField(fields[1])
		if kinds[kind] == "" || kind == "migrated" {
			continue
		}
		out[strings.Join(fields, " ")] = true
	}
	return out
}

// addedValidEvidence reports whether after adds newer or newly dated valid evidence compared to before.
func addedValidEvidence(before, after []Section, now time.Time) bool {
	if confirmed(after, now) > confirmed(before, now) {
		return true
	}
	prev := validEvidenceSet(before, now)
	for line := range validEvidenceSet(after, now) {
		if !prev[line] {
			return true
		}
	}
	return false
}

var (
	historicalSectionWords = lazyre.New(`(?i)(?:^|[^a-z])(historical|superseded|deprecated|obsolete)(?:$|[^a-z])`)
	historicalSectionCJK   = []string{"历史", "已取代", "已废弃", "已作废", "已过时", "旧版", "旧方案"} // i18n-ignore: Markdown heading markers
)

// historicalSections lists level>=2 non-evidence headings that describe themselves as historical or superseded.
func historicalSections(sections []Section) []string {
	var out []string
	for _, s := range sections {
		if s.Level < 2 || isEvidence(s) {
			continue
		}
		matched := historicalSectionWords.MatchString(s.Heading)
		if !matched {
			for _, kw := range historicalSectionCJK {
				if strings.Contains(s.Heading, kw) {
					matched = true
					break
				}
			}
		}
		if matched && !slices.Contains(out, s.Heading) {
			out = append(out, s.Heading)
		}
	}
	return out
}

// PagePatch is what Patch changes on a page. An empty Summary leaves the page's own.
type PagePatch struct {
	Edits   []BodyEdit
	Summary string
	Topics  []string
	Verify  []string
	Dispute string
	Preview bool
	Rule    *RuleWrite // the owner's rule the page states, proved by the caller
}

const maxDisputeRunes = 200

func (e *Engine) Patch(ctx context.Context, ref string, p PagePatch, source string) (ChangeResult, error) {
	i := strings.LastIndex(ref, "@")
	if i < 1 || len(ref)-i != 65 {
		return ChangeResult{}, errors.New("an edit needs the ref a read returned, with its revision")
	}
	summary := strings.Join(strings.Fields(p.Summary), " ")
	dispute := strings.Join(strings.Fields(p.Dispute), " ")
	if dispute != "" {
		if utf8.RuneCountInString(dispute) > maxDisputeRunes {
			return ChangeResult{}, fmt.Errorf("dispute is one short note of at most %d characters", maxDisputeRunes)
		}
		if len(p.Edits) > 0 || summary != "" || len(p.Topics) > 0 || p.Rule != nil {
			return ChangeResult{}, errors.New("dispute records a note without editing the page; leave edits, summary, topics and rule out")
		}
		change := Change{Operation: "patch", Paths: []string{ref[:i]}, Dispute: dispute, DryRun: p.Preview,
			Message: "knowledge: note a dispute", source: source, expected: ref}
		return e.Change(ctx, change)
	}
	if len(p.Edits) == 0 && summary == "" && len(p.Topics) == 0 && p.Rule == nil {
		return ChangeResult{}, errors.New("give at least one edit, a summary or topics, or a dispute")
	}
	change := Change{Operation: "patch", Paths: []string{ref[:i]}, Edits: p.Edits, Verify: p.Verify, DryRun: p.Preview,
		Message: "knowledge: update verified article", source: source, expected: ref, Set: map[string]string{}}
	if summary != "" {
		change.Set["summary"] = summary
	}
	if len(p.Topics) != 0 {
		change.Add = map[string][]string{"topics": p.Topics}
	}
	if p.Rule != nil {
		change.rule, change.owner, change.Message = p.Rule, true, "knowledge: the owner set a rule"
	}
	return e.Change(ctx, change)
}

func checkAffected(pages []Page, changes map[string]update, c Change, now time.Time) error {
	aliases := map[string]string{}
	for _, page := range pages {
		if !strings.HasPrefix(page.Path, "knowledge/") {
			continue
		}
		_, touched := changes[page.Path]
		if c.createOnly && !touched && strings.EqualFold(page.Metadata.Title, c.Set["title"]) && page.Metadata.Domain == c.Set["domain"] {
			return ErrAlreadyExists
		}
		if touched {
			for _, warning := range pageWarnings(page, now) {
				// A patch preserves last_confirmed. An old but valid date is
				// still visible to readers and Doctor after a partial edit.
				if c.Operation == "patch" && warning.Code == "stale" {
					if _, err := time.Parse(time.DateOnly, page.Metadata.LastConfirmed); err == nil {
						continue
					}
				}
				return fmt.Errorf("affected page check: %s: %s", warning.Code, map[string]string{
					"stale":            "the evidence is too old for this kind of page; verify it again and give the new date",
					"missing_evidence": "keep an Evidence section",
					"summary_language": "the summary has to say it in both Chinese and English",
				}[warning.Code])
			}
		}
		for _, alias := range page.Metadata.Aliases {
			key := strings.ToLower(strings.Join(strings.Fields(alias), " "))
			other := aliases[key]
			_, changed := changes[other]
			if touched && !validAlias(alias) || other != "" && other != page.Path && (touched || changed) {
				return errors.New("affected page check: invalid_alias")
			}
			if other == "" || touched {
				aliases[key] = page.Path
			}
		}
	}
	return nil
}
