package knowledge

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type Change struct {
	source           string
	expected         string
	createOnly       bool
	Operation        string
	Paths            []string
	Body             *string
	Reason           string
	Message          string
	SupersededBy     string
	Date             string
	Set              map[string]string
	Add              map[string][]string
	Remove           map[string][]string
	Verify           []string
	AllowSectionDrop bool
	Clear            []string
	Edits            []BodyEdit
	Dispute          string
	NoPublish        bool
	DryRun           bool
	rule             *RuleWrite // the owner's rule this change writes
	owner            bool       // may change a rule
}

// RuleDispute is a dispute raised against a standing rule page, surfaced through supervision -> Main.
type RuleDispute struct {
	Page string
	Rule string
	Note string
}

type ChangeResult struct {
	Ref       string   `json:"ref,omitempty"`
	Status    string   `json:"status"`
	Paths     []string `json:"changed_paths,omitzero"`
	Commit    string   `json:"commit,omitempty"`
	Published bool     `json:"published"`
	// PublishError is why the commit has not reached the remote yet.
	PublishError string         `json:"publish_error,omitempty"`
	Recall       []RecallResult `json:"recall,omitzero"`
	// Lost are the saved questions that found the page before this change and do not any more.
	Lost []string `json:"no_longer_answers,omitempty"`
	// Rules are those in force that a rule write has to answer before anything is written.
	Rules []Rule `json:"rules_in_force,omitempty"`
	// Old are the places that still say what a replaced rule said, the rule's own page and About me first.
	Old  []Copy `json:"still_says_the_old,omitempty"`
	Hint string `json:"hint,omitempty"`
	// Rule is what a rule write did, for the owner to be told of.
	Rule *RuleChange `json:"-"`
	// Memory is what a non-rule create or patch wrote, for the main conversation feed.
	Memory *MemoryChange `json:"-"`
	// DisputedRule is set when a dispute was recorded on a standing rule page.
	DisputedRule *RuleDispute `json:"-"`
	message      string       // the commit's message, when planning found one that says better what the write is
}

type RecallResult struct {
	Query   string `json:"query"`
	Matched bool   `json:"matched"`
	Rank    int    `json:"rank,omitempty"`
}

type update struct {
	before []byte
	after  []byte
	mode   fs.FileMode
}

func (e *Engine) Change(ctx context.Context, c Change) (ChangeResult, error) {
	if len(c.Paths) == 0 {
		return ChangeResult{}, errors.New("knowledge changes require a Markdown page")
	}
	for _, name := range c.Paths {
		if !pagePath(name) || (c.Operation == "doc-index" && !isCache(name)) ||
			(c.Operation != "doc-index" && !strings.HasPrefix(name, "knowledge/")) {
			return ChangeResult{}, errors.New("knowledge path does not match the selected operation")
		}
	}
	opts := TransactionOptions{source: c.source, Message: c.Message, NoPublish: c.NoPublish, DryRun: c.DryRun, owner: c.owner}
	return e.transact(ctx, opts, func(ctx context.Context, r repo, root *os.Root, result *ChangeResult) (map[string]update, error) {
		retyping := c.Operation == "retype"
		if retyping {
			if len(c.Paths) != 1 {
				return nil, errors.New("retype requires one source page")
			}
			dest, err := retypeDestination(c.Paths[0], c.Set["entity_type"])
			if err != nil {
				return nil, err
			}
			c.Paths = append(slices.Clone(c.Paths), dest)
			c.Operation = "move"
		}
		var domainErr error
		if c.createOnly && c.Set["domain"] == "" {
			domains, err := loadNamed(root, "domains")
			if err != nil {
				return nil, err
			}
			names := sortedKeys(domains)
			if len(names) != 1 {
				quoted := make([]string, len(names))
				for i, n := range names {
					quoted[i] = strconv.Quote(n)
				}
				domainErr = fmt.Errorf("name the domain of the page; the store has: %s", strings.Join(quoted, ", "))
				if c.rule == nil {
					return nil, domainErr
				}
			} else {
				c.Set["domain"] = names[0]
			}
		}
		if c.expected != "" {
			data, err := readPage(root, c.Paths[0])
			if err != nil || revision(r.Store, c.Paths[0], data) != c.expected {
				return nil, ErrRevision
			}
		}
		var rules rulePlan
		if c.rule != nil {
			corpus, err := e.indexed(ctx, r)
			if err != nil {
				return nil, err
			}
			if rules, err = planRule(root, corpus.pages, &c, e.now()); err != nil {
				if domainErr != nil {
					return nil, fmt.Errorf("%s; %s", domainErr.Error(), err.Error())
				}
				return nil, err
			}
			if domainErr != nil {
				return nil, domainErr
			}
			result.message = c.Message
			if rules.question != nil {
				result.Status, result.Rules = "answer_replaces", rules.question
				result.Hint = "Nothing is written. Send it again with replaces: the page of the rule it replaces, same:<page> when it says that rule again, or none."
				return nil, nil
			}
		}
		changes, err := planChanges(root, c, e.now())
		if err != nil {
			return nil, err
		}
		for _, also := range rules.also {
			one, err := planChanges(root, also, e.now())
			if err != nil {
				return nil, err
			}
			maps.Copy(changes, one)
		}
		if c.Operation != "move" {
			if err := validatePageSizes(changes); err != nil {
				return nil, err
			}
		}
		corpus, err := e.indexed(ctx, r)
		if err != nil {
			return nil, err
		}
		pages := corpus.pages
		if err := planLinks(root, pages, c, changes); err != nil {
			return nil, err
		}
		if retyping {
			if err := rewriteEntityReferences(root, pages, c, changes); err != nil {
				return nil, err
			}
		}
		if c.Operation == "move" {
			// A move may rewrite links or entity references in other pages.
			if err := validatePageSizes(changes); err != nil {
				return nil, err
			}
		}
		saved, err := savedQuestions(root, c)
		if err != nil {
			return nil, err
		}
		overlay, err := verifyChanges(ctx, corpus, changes, c, r.Path, e.now())
		if err != nil {
			return nil, err
		}
		result.Recall, result.Lost, err = askQuestions(ctx, corpus, overlay, c, saved, r.Path, e.now())
		if err != nil {
			return nil, err
		}
		if c.rule != nil {
			states := ruleStates(changes)
			if !rules.confirm {
				scope := ruleFields(c.Paths[0], changes[c.Paths[0]].after).AppliesTo
				if err := overBudget(rulesOf(overlay), e.now(), []string{scope}); err != nil {
					return nil, err
				}
				if len(rules.old) > 0 {
					if result.Old = staleCopies(overlay, c.Paths[0], c.rule.AboutMe, rules.old); len(result.Old) > 0 {
						result.Hint = "Say it once: rewrite these lines on the rule's own page, and on the others put a link to it in their place."
					}
				}
			}
			result.Rule = rules.describe(c, states, e.now().UTC().Format(time.DateOnly))
			result.Hint = cmp.Or(result.Hint, rules.hint)
		}
		if err := planRecall(root, c, *result, changes); err != nil {
			return nil, err
		}
		if err := planRegistry(root, changes); err != nil {
			return nil, err
		}
		if c.rule == nil && c.Dispute == "" && !c.DryRun {
			result.Memory = describeMemory(root, r.Path, c, changes)
		}
		if c.source != "" && !c.DryRun {
			name := c.Paths[0]
			result.Ref = revision(r.Store, name, changes[name].after)
		}
		if c.Operation == "patch" && len(c.Paths) == 1 {
			name := c.Paths[0]
			if ch, ok := changes[name]; ok {
				if c.Dispute != "" {
					if before, parseErr := parsePage(name, string(ch.before)); parseErr == nil && before.Metadata.Rule != "" {
						result.DisputedRule = &RuleDispute{Page: name, Rule: before.Metadata.Rule, Note: c.Dispute}
						result.Hint = "Dispute recorded on the rule page and reported up for the owner. Only the owner changes a rule."
					} else {
						result.Hint = "Dispute recorded; it clears when the page is patched with new evidence."
					}
				} else if after, parseErr := parsePage(name, string(ch.after)); parseErr == nil && after.Metadata.EntityType != "incident" {
					if dead := historicalSections(after.Sections); len(dead) > 0 {
						note := "Trim historical/superseded sections (Git keeps history): " + strings.Join(dead, ", ")
						if result.Hint == "" {
							result.Hint = note
						} else {
							result.Hint += " " + note
						}
					}
				}
			}
		}
		return changes, nil
	})
}

func planChanges(root *os.Root, c Change, now time.Time) (map[string]update, error) {
	changes := map[string]update{}
	var destination string
	if c.Operation == "move" {
		if len(c.Paths) != 2 || c.Paths[0] == c.Paths[1] {
			return nil, errors.New("move requires distinct source and destination pages")
		}
		destination = c.Paths[1]
		c.Paths = c.Paths[:1]
		if _, err := root.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("knowledge destination must not exist")
		}
	}
	if c.Operation != "retire" && len(c.Paths) != 1 {
		return nil, errors.New("expected one knowledge page")
	}
	for _, name := range c.Paths {
		change := update{mode: 0600}
		st, err := root.Lstat(name)
		if c.createOnly && err == nil {
			return nil, ErrAlreadyExists
		}
		if err == nil {
			change.before, err = readPage(root, name)
			change.mode = st.Mode().Perm()
		} else if errors.Is(err, os.ErrNotExist) && c.Operation == "upsert" {
			err = nil
		}
		if err != nil {
			return nil, errors.New("could not open the knowledge page for editing")
		}
		p, err := parsePage(name, string(change.before))
		if err != nil {
			return nil, err
		}
		switch c.Operation {
		case "upsert", "patch", "retire", "doc-index":
			change.after, err = editPage(p, c, now)
		case "move":
			moved := p
			moved.Path = destination
			if next := c.Set["entity_type"]; next != "" {
				if p.Metadata.EntityID == "" || p.Metadata.EntityType == next {
					return nil, errors.New("retype requires a different entity type")
				}

				metadata, parseErr := pageMetadata(p.header)
				if parseErr != nil {
					return nil, parseErr
				}
				kind := kinds()[next]
				metadata["entity_type"] = next
				metadata["type"] = kind.Type
				metadata["role"] = kind.Role
				metadata["entity_id"] = next + ":" + strings.TrimSuffix(path.Base(destination), ".md")
				if moved.header, err = updateHeader(p.header, metadata); err != nil {
					return nil, err
				}
			}
			changes[destination] = update{after: assemblePage(moved.header, moved.body), mode: change.mode}
		case "remove":
		default:
			return nil, errors.New("unknown knowledge mutation")
		}
		if err != nil {
			return nil, err
		}
		if slices.Equal(change.before, change.after) {
			return nil, errors.New("mutation does not change the knowledge page")
		}
		changes[name] = change
	}
	return changes, nil
}

func pageMetadata(header string) (map[string]any, error) {
	metadata := map[string]any{}
	if err := yaml.Unmarshal([]byte(header), &metadata); err != nil {
		return nil, errors.New("invalid knowledge frontmatter")
	}
	return metadata, nil
}

func editPage(p sourcePage, c Change, now time.Time) ([]byte, error) {
	body := p.body
	header := p.header
	switch c.Operation {
	case "upsert":
		if c.Body == nil {
			return nil, errors.New("upsert requires a Markdown body")
		}
		body = *c.Body
		if !c.AllowSectionDrop && dropsSection(p.Sections, splitSections(body, 0)) {
			return nil, errors.New("upsert would drop an existing section")
		}
	case "patch":
		if c.Dispute != "" {
			if p.Metadata.Status != "current" {
				return nil, errors.New("only a current page can be disputed")
			}
			entry := now.UTC().Format(time.DateOnly) + ": " + c.Dispute
			if slices.Contains(p.Metadata.Disputed, entry) {
				return nil, errors.New("mutation does not change the knowledge page")
			}
			c.Add = maps.Clone(c.Add)
			if c.Add == nil {
				c.Add = map[string][]string{}
			}
			c.Add["disputed"] = []string{entry}
			if drop := len(p.Metadata.Disputed) - maxDisputes + 1; drop > 0 {
				c.Remove = maps.Clone(c.Remove)
				if c.Remove == nil {
					c.Remove = map[string][]string{}
				}
				c.Remove["disputed"] = append(c.Remove["disputed"], p.Metadata.Disputed[:drop]...)
			}
			break
		}
		var err error
		body, err = applyBodyEdits(body, c.Edits)
		if err != nil {
			return nil, err
		}
		afterSections := splitSections(body, 0)
		// The evidence dates the page, as it did when the page was made.
		if date := confirmed(afterSections, now); header != "" && c.Set["last_confirmed"] == "" && date > p.Metadata.LastConfirmed {
			set := map[string]string{"last_confirmed": date}
			maps.Copy(set, c.Set)
			c.Set = set
		}
		// New verified evidence resolves open disputes automatically.
		if len(p.Metadata.Disputed) > 0 && addedValidEvidence(p.Sections, afterSections, now) {
			c.Clear = append(slices.Clone(c.Clear), "disputed")
		}
	case "retire":
		if p.Metadata.Status != "current" || strings.TrimSpace(c.Reason) == "" {
			return nil, errors.New("retire requires a current page and a reason")
		}
		date := c.Date
		if date == "" {
			date = now.UTC().Format(time.DateOnly)
		}
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return nil, errors.New("retirement date must be YYYY-MM-DD")
		}
		title, rest, found := strings.Cut(body, "\n")
		if !found || !strings.HasPrefix(title, "# ") {
			return nil, errors.New("retirement requires a page title")
		}
		state := "deprecated"
		c.Set = map[string]string{}
		if c.SupersededBy != "" {
			state = "superseded"
			c.Set["superseded_by"] = c.SupersededBy
		}
		c.Set["status"] = state
		body = title + "\n\n> " + strings.ToUpper(state) + " (" + date + "): " +
			strings.Join(strings.Fields(c.Reason), " ") + "\n\n" + strings.TrimLeft(rest, "\r\n")
	}
	if len(c.Set)+len(c.Add)+len(c.Remove)+len(c.Clear) > 0 {
		meta, err := pageMetadata(header)
		if err != nil {
			return nil, err
		}
		for _, key := range c.Clear {
			if _, ok := c.Set[key]; ok || len(c.Add[key])+len(c.Remove[key]) > 0 {
				return nil, errors.New("cannot clear and update the same metadata field")
			}
			delete(meta, key)
		}
		for key, value := range c.Set {
			meta[key] = value
		}
		for key, old := range c.Remove {
			values := metadataList(meta[key])
			meta[key] = slices.DeleteFunc(values, func(value string) bool { return slices.Contains(old, value) })
		}
		for key, added := range c.Add {
			values := metadataList(meta[key])
			for _, value := range added {
				if !slices.Contains(values, value) {
					values = append(values, value)
				}
			}
			meta[key] = values
		}
		if c.Operation == "upsert" {
			kind, _ := meta["entity_type"].(string)
			if kind != p.Metadata.EntityType && p.Metadata.EntityType != "" {
				return nil, errors.New("cannot change an existing page's entity type")
			}
			if kind != "" {
				meta["entity_id"] = kind + ":" + strings.TrimSuffix(path.Base(p.Path), ".md")
				meta["role"] = kind
				meta["type"] = kinds()[kind].Type
			}
		}
		if header, err = updateHeader(header, meta); err != nil {
			return nil, err
		}
	}
	return assemblePage(header, body), nil
}

func metadataList(v any) []string {
	var result []string
	switch values := v.(type) {
	case []any:
		for _, value := range values {
			if s, ok := value.(string); ok {
				result = append(result, s)
			}
		}
	case []string:
		return values
	case string:
		result = append(result, values)
	}
	return result
}

func assemblePage(header, body string) []byte {
	if header == "" {
		return []byte(body)
	}
	return []byte("---\n" + header + "\n---\n" + body)
}

func dropsSection(before, after []Section) bool {
	for _, s := range before {
		if s.Level == 2 && !slices.ContainsFunc(after, func(o Section) bool { return o.Level == 2 && s.Heading == o.Heading }) {
			return true
		}
	}
	return false
}

func validMessage(message string) bool {
	lower := strings.ToLower(strings.TrimSpace(message))
	return lower != "" && lower != "wip" && lower != "checkpoint" && lower != "tmp" &&
		!strings.HasPrefix(lower, "wip:") && !strings.ContainsAny(message, "\r\n\x00")
}

func languages(text string) (han, latin bool) {
	for _, c := range text {
		han = han || unicode.Is(unicode.Han, c)
		latin = latin || unicode.Is(unicode.Latin, c)
	}
	return han, latin
}

func validatePageSizes(changes map[string]update) error {
	for _, name := range sortedKeys(changes) {
		change := changes[name]
		if size, limit := len(change.after), pageWriteLimit(len(change.before)); size > limit {
			return fmt.Errorf("the page would have %d bytes, %d over its limit; remove what no longer holds, or give a section a page of its own; the largest sections: %s",
				size, size-limit, largestSections(change.after))
		}
	}
	return nil
}

func largestSections(page []byte) string {
	_, body, _, _ := splitFrontmatter(string(page))
	sections := slices.DeleteFunc(splitSections(body, 0), func(s Section) bool { return s.Level == 0 })
	slices.SortStableFunc(sections, func(a, b Section) int { return cmp.Compare(len(b.Text), len(a.Text)) })
	var sizes []string
	for _, s := range sections[:min(5, len(sections))] {
		sizes = append(sizes, fmt.Sprintf("%q (%d bytes)", s.Heading, len(s.Text)))
	}
	return strings.Join(sizes, " | ")
}

// verifyChanges checks what a change would leave, and returns the corpus with it.
func verifyChanges(ctx context.Context, corpus searchSnapshot, changes map[string]update, c Change, root string, now time.Time) ([]Page, error) {
	pages := corpus.pages
	index := map[string]Page{}
	for _, p := range pages {
		index[p.Path] = p
	}
	for _, name := range sortedKeys(changes) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		change := changes[name]
		delete(index, name)
		if change.after == nil {
			continue
		}
		if !utf8.Valid(change.after) {
			return nil, errors.New("knowledge page is not valid UTF-8")
		}
		if strings.Contains(string(change.after), "[REDACTED") {
			return nil, errors.New("knowledge page has a [REDACTED] mark, which stands for text a read may not show; leave that text as it is")
		}
		if line := sensitive(string(change.after), root); line != "" {
			return nil, fmt.Errorf("knowledge page holds a sensitive value; remove it from: %q", line)
		}
		p, err := parsePage(name, string(change.after))
		if err != nil {
			return nil, err
		}
		if c.Operation == "upsert" {
			m := p.Metadata
			if _, explicitlyConfirmed := c.Set["last_confirmed"]; !explicitlyConfirmed {
				return nil, errors.New("upsert requires an explicit verification date")
			}
			han, latin := languages(m.Summary)
			_, dateErr := time.Parse(time.DateOnly, m.LastConfirmed)
			kind, valid := kinds()[m.EntityType]
			if !han || !latin {
				return nil, errors.New("the summary has to say it in both Chinese and English")
			}
			if !valid || kind.Role == "reference" || m.Domain == "" || len(m.Source) == 0 || dateErr != nil {
				return nil, errors.New("upsert requires an entity type, domain, evidence source and verification date")
			}
			for _, source := range m.Source {
				if evidenceKinds()[source] == "" {
					return nil, errors.New("unknown knowledge evidence kind")
				}
			}
			if m.EntityType != "index" && !hasEvidence(p.Sections) {
				return nil, errors.New("upsert requires an evidence section")
			}
			if !bilingualQueries(c.Verify) {
				return nil, errors.New("ask at least one question in Chinese and one in English only")
			}
		}
		if len(pages) > 0 {
			p.Page.lexicon = pages[0].lexicon
		}
		p.Page.Sections = retrievalSections(p)
		tokenizeSections(p.Page)
		index[name] = p.Page
	}
	overlay := []Page{}
	for _, name := range sortedKeys(index) {
		overlay = append(overlay, index[name])
	}
	if err := checkChangedRules(overlay, changes); err != nil {
		return nil, err
	}
	if c.source != "" {
		if err := checkAffected(overlay, changes, c, now); err != nil {
			return nil, err
		}
	}
	// A fault that was there before is not this change's, and must not stop it.
	before, after := faults(pages), faults(overlay)
	for _, fault := range sortedKeys(after) {
		if !before[fault] {
			return nil, errors.New(fault)
		}
	}
	return overlay, nil
}

// faults is what is wrong between pages: an identity two of them claim, a replacement or a related
// entity that no page is.
func faults(pages []Page) map[string]bool {
	ids, found := map[string]bool{}, map[string]bool{}
	for _, p := range pages {
		id := p.Metadata.EntityID
		if ids[id] {
			found[p.Path+": knowledge entity ID is already in use: "+id] = true
		}
		ids[id] = id != ""
	}
	for _, p := range pages {
		m := p.Metadata
		if m.Status == "superseded" && (!ids[m.SupersededBy] || m.EntityID == m.SupersededBy) {
			found[p.Path+": superseded page must refer to an existing replacement"] = true
		}
		for _, relation := range m.Relations {
			src, verb, dst := parseRelation(m.EntityID, relation)
			if !ids[src] || !ids[dst] || relationKinds()[verb] == "" || src != m.EntityID && dst != m.EntityID {
				found[p.Path+": knowledge relation must use a known verb and connect existing entities: "+relation] = true
			}
		}
	}
	return found
}

// askQuestions asks the corpus with a change in it what the change was given to verify, each of
// which has to find the page, and returns the saved questions the page no longer answers.
//
// A page's rank moves with every other page, so a saved question is only asked again when the
// change took a word it was found by. Whether the page should still answer it is for the writer to
// say: it is reported and dropped, and stops no write.
func askQuestions(ctx context.Context, corpus searchSnapshot, overlay []Page, c Change, saved []string, root string, now time.Time) (asked []RecallResult, lost []string, err error) {
	target := c.Paths[0]
	if c.Operation == "move" {
		target = c.Paths[1]
	}
	var lex *lexicon
	if len(corpus.pages) > 0 {
		lex = corpus.pages[0].lexicon
	}
	after := sync.OnceValue(func() preparedSearch { return prepareSearch(overlay) })
	ask := func(q string) RecallResult {
		if lex != nil && lex.observe != nil {
			lex.observe("verify", q)
		}
		return rankOf(after(), q, target, now)
	}
	asked = []RecallResult{}
	for _, q := range c.Verify {
		if err := ctx.Err(); err != nil {
			return asked, nil, err
		}
		if redact(q, root) != q || len(terms(q)) == 0 {
			return nil, nil, errors.New("a recall question has no words to search for, or holds a sensitive value")
		}
		found := ask(q)
		if asked = append(asked, found); !found.Matched {
			first := after().rank(q, SearchOptions{Top: 3}, now).Scored
			return asked, nil, unfound(q, lex.tokenize(q), pageWords(overlay, target), first)
		}
	}
	had, has := pageWords(corpus.pages, c.Paths[0]), pageWords(overlay, target)
	for _, q := range saved {
		if err := ctx.Err(); err != nil {
			return asked, nil, err
		}
		if slices.ContainsFunc(lex.tokenize(q), func(word string) bool { return had[word] && !has[word] }) &&
			!ask(q).Matched && rankOf(corpus.ranker(), q, c.Paths[0], now).Matched {
			lost = append(lost, q)
		}
	}
	return asked, lost, ctx.Err()
}

// unfound refuses a question that does not find the page and says what to change: its words the page lacks, and the
// pages found first, by path alone.
func unfound(q string, words []string, page map[string]bool, first []ScoredHit) error {
	var hint []string
	if lacking := slices.DeleteFunc(words, func(word string) bool { return page[word] }); len(lacking) > 0 {
		hint = append(hint, "not on the page: "+strings.Join(lacking, " "))
	}
	var paths []string
	for _, hit := range first {
		if !slices.Contains(paths, hit.Path) { // two sections of a page are two hits
			paths = append(paths, hit.Path)
		}
	}
	if len(paths) > 0 {
		hint = append(hint, "found first: "+strings.Join(paths, ", ")+" (patch one of those if it already says this)")
	}
	why := fmt.Sprintf("question %q does not find the page; ask it in words the page has", q)
	if len(hint) > 0 {
		why += " (" + strings.Join(hint, "; ") + ")"
	}
	return errors.New(why)
}

// pageWords is everything one of pages can be found by.
func pageWords(pages []Page, name string) map[string]bool {
	words := map[string]bool{}
	for _, page := range pages {
		if page.Path != name {
			continue
		}
		for _, section := range page.Sections {
			for _, field := range section.Fields {
				for word := range field.Words {
					words[word] = true
				}
			}
		}
	}
	return words
}

// rankOf is whether, and where, a question finds its page.
func rankOf(ranker preparedSearch, query, target string, now time.Time) RecallResult {
	for _, hit := range ranker.rank(query, SearchOptions{Top: 8}, now).Scored {
		if hit.Path == target {
			return RecallResult{Query: query, Matched: true, Rank: hit.Rank}
		}
	}
	return RecallResult{Query: query}
}

func bilingualQueries(queries []string) bool {
	chinese, english := false, false
	for _, query := range queries {
		han, latin := languages(query)
		chinese = chinese || han
		english = english || latin && !han
	}
	return chinese && english
}

// commit applies changes and commits them, or leaves the checkout as it was. A caller that goes
// away before Git commits gets the latter.
func (r repo) commit(ctx context.Context, root *os.Root, changes map[string]update, message string) (string, error) {
	names := sortedKeys(changes)
	if err := r.clean(ctx); err != nil {
		return "", err
	}
	head, _ := r.call(ctx, "rev-parse", "--verify", "HEAD")
	applied := []string{}
	staging := false
	rollback := func(cause error) error {
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackBudget)
		defer cancel()
		actual, _ := r.call(recovery, "rev-parse", "--verify", "HEAD")
		if actual != head {
			return errors.Join(cause, errors.New("Git HEAD changed; check the knowledge checkout"))
		}
		var added, tracked []string
		for _, name := range applied {
			change := changes[name]
			if err := applyFile(root, name, change.before, change.mode); err != nil {
				return errors.Join(cause, errors.New("could not roll back all knowledge files"))
			}
			if head == "" || change.before == nil {
				added = append(added, name)
			} else {
				tracked = append(tracked, name)
			}
		}
		if !staging {
			return cause
		}
		var err error
		if len(added) > 0 {
			_, err = r.call(recovery, append([]string{"rm", "-f", "--cached", "--ignore-unmatch", "--"}, added...)...)
		}
		if len(tracked) > 0 {
			_, restoreErr := r.call(recovery, append([]string{"restore", "--staged", "--"}, tracked...)...)
			err = errors.Join(err, restoreErr)
		}
		return errors.Join(cause, err)
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return "", rollback(err)
		}
		change := changes[name]
		if err := applyFile(root, name, change.after, change.mode); err != nil {
			return "", rollback(errors.New("could not apply the knowledge file change"))
		}
		applied = append(applied, name)
	}
	staging = true
	if _, err := r.call(ctx, append([]string{"add", "-A", "--"}, names...)...); err != nil {
		return "", rollback(err)
	}
	if err := ctx.Err(); err != nil {
		return "", rollback(err)
	}
	if _, err := r.call(ctx, append([]string{"commit", "--only", "-m", message, "--"}, names...)...); err != nil {
		return "", rollback(err)
	}
	// The commit exists now, whether or not the caller still waits for its name.
	value, err := r.call(context.WithoutCancel(ctx), "rev-parse", "--verify", "HEAD")
	return strings.TrimSpace(value), err
}

func applyFile(root *os.Root, name string, data []byte, mode fs.FileMode) error {
	if err := checkParents(root, name); err != nil {
		return err
	}
	if data == nil {
		return root.Remove(name)
	}
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	temp := name + ".tmp-" + rand.Text()
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return root.Rename(temp, name)
}
