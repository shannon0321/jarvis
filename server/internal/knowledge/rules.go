package knowledge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A standing rule is a sentence of the owner's that holds for every hand-out in its scope. It is the header field rule
// of a decision page of its own, with applies_to and until; the page says why. Only a write that proved the owner's
// word changes those fields (transact refuses every other). A rule ends when a later one replaces it, when its until
// passes, or when the owner ends it.

const (
	// ScopeGlobal is the scope of a rule for all work; every other is one repository's, repo:<id>.
	ScopeGlobal = "global"
	// MaxRules and MaxRuleBytes bound what one hand-out carries: the global rules with those of one repository.
	MaxRules     = 15
	MaxRuleBytes = 2200
	maxRuleRunes = 200
	maxDisputes  = 3
	mostQuotes   = 3
	mostCopies   = 3
	ownerKind    = "user_confirmed"
)

// ErrOwnerOnly refuses a write that would change a rule without the owner's word.
var ErrOwnerOnly = errors.New("only the owner changes a rule: the main conversation records one with their words, or Settings ends it")

// Rule is a standing rule as its page states it.
type Rule struct {
	Page   string `json:"page"`
	Name   string `json:"-"` // the page's short name, as a hand-out names it
	Text   string `json:"rule"`
	Scope  string `json:"applies_to"`
	Until  string `json:"until,omitempty"`
	Since  string `json:"since,omitempty"`
	Status string `json:"-"`
	// Quotes are the owner's words and answers behind it, newest first.
	Quotes   []string `json:"-"`
	Disputed []string `json:"disputed,omitempty"`
}

// InForce says whether r holds on day.
func (r Rule) InForce(day time.Time) bool {
	return r.Status == "current" && (r.Until == "" || r.Until >= day.UTC().Format(time.DateOnly))
}

// Select are the rules in force on day for work in repos: the global ones, then each repository's in the order given,
// each scope's oldest first, so that a new rule comes after the ones told before.
func Select(rules []Rule, day time.Time, repos ...string) []Rule {
	var out []Rule
	for _, scope := range append([]string{ScopeGlobal}, repos...) {
		var of []Rule
		for _, r := range rules {
			if r.Scope == scope && r.InForce(day) {
				of = append(of, r)
			}
		}
		slices.SortFunc(of, func(a, b Rule) int { return cmp.Or(cmp.Compare(a.Since, b.Since), cmp.Compare(a.Page, b.Page)) })
		out = append(out, of...)
	}
	return out
}

// Within keeps of rules, in their order, those one hand-out can carry, and says how many it leaves out.
func Within(rules []Rule) (kept []Rule, left int) {
	size := 0
	for i, r := range rules {
		if size += handedBytes(r); i == MaxRules || size > MaxRuleBytes {
			return rules[:i], len(rules) - i
		}
	}
	return rules, 0
}

// handedBytes is what a rule takes of a hand-out: one line with its number, sentence and page name.
func handedBytes(r Rule) int { return len("15.  ()\n") + len(r.Text) + len(r.Name) }

// Rules are every rule the store holds, in force or ended: the global ones first, then by repository, oldest first.
func (e *Engine) Rules(ctx context.Context) ([]Rule, error) {
	rules, _, err := e.Standing(ctx)
	return rules, err
}

// Standing is what a hand-out is made of, from one version of the store: every rule, in the order of Rules, and the
// current repository pages' names, by which the work's repository is recognized.
func (e *Engine) Standing(ctx context.Context) ([]Rule, []Repository, error) {
	var pages []Page
	err := e.view(ctx, func(r repo) (err error) {
		pages, err = e.corpus(ctx, r)
		return err
	})
	rules := rulesOf(pages)
	slices.SortFunc(rules, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(btoi(a.Scope != ScopeGlobal), btoi(b.Scope != ScopeGlobal)), cmp.Compare(a.Scope, b.Scope),
			cmp.Compare(a.Since, b.Since), cmp.Compare(a.Page, b.Page))
	})
	return rules, repositoriesOf(pages, rules), err
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// successors maps a repository page superseded by another to the one that took its place.
func successors(pages []Page) map[string]string {
	next := map[string]string{}
	for _, p := range pages {
		if m := p.Metadata; m.EntityType == "repo" && m.Status == "superseded" && strings.HasPrefix(m.SupersededBy, "repo:") {
			next[m.EntityID] = m.SupersededBy
		}
	}
	return next
}

// follow is the repository that scope is now: its rules go with it when its page is merged into another.
func follow(next map[string]string, scope string) string {
	for range next { // a chain, and no cycle runs on
		to, ok := next[scope]
		if !ok {
			break
		}
		scope = to
	}
	return scope
}

func rulesOf(pages []Page) []Rule {
	next := successors(pages)
	var out []Rule
	for _, p := range pages {
		m := p.Metadata
		if m.Rule == "" || !strings.HasPrefix(p.Path, "knowledge/") {
			continue
		}
		out = append(out, Rule{Page: p.Path, Name: pageName(p.Path), Text: m.Rule, Scope: follow(next, strings.Join(m.AppliesTo, ",")),
			Until: m.Until, Since: m.LastConfirmed, Status: m.Status, Quotes: newestFirst(m.Said), Disputed: m.Disputed})
	}
	return out
}

func pageName(page string) string { return strings.TrimSuffix(path.Base(page), ".md") }

func newestFirst(said []string) []string {
	quotes := slices.Clone(said)
	slices.Reverse(quotes)
	return quotes
}

// Repository is what a repository page calls its repository, in lower case: the name in its id and its aliases. One
// that rules still apply to is recognized without a current page too, so no page change takes its rules away.
type Repository struct {
	ID    string
	Names []string
}

func repositoriesOf(pages []Page, rules []Rule) []Repository {
	var out []Repository
	claimed := map[string]bool{}
	named := func(id string, current bool) []string {
		_, name, _ := strings.Cut(id, ":")
		names := []string{strings.ToLower(name)}
		for _, p := range pages {
			if m := p.Metadata; m.EntityType == "repo" && m.EntityID == id && (m.Status == "current") == current {
				for _, alias := range m.Aliases {
					if alias = strings.ToLower(alias); !slices.Contains(names, alias) {
						names = append(names, alias)
					}
				}
			}
		}
		return names
	}
	add := func(id string, names []string) {
		if id != "" && len(names) > 0 && !slices.ContainsFunc(out, func(r Repository) bool { return r.ID == id }) {
			out = append(out, Repository{ID: id, Names: names})
		}
	}
	for _, p := range pages {
		if m := p.Metadata; m.EntityType == "repo" && m.Status == "current" {
			add(m.EntityID, named(m.EntityID, true))
		}
	}
	for _, r := range out {
		for _, name := range r.Names {
			claimed[name] = true
		}
	}
	for _, r := range rules {
		if r.Scope != ScopeGlobal {
			add(r.Scope, slices.DeleteFunc(named(r.Scope, false), func(name string) bool { return claimed[name] }))
		}
	}
	return out
}

// Mentions counts where word stands in text on its own: an ASCII end of it does not touch another letter, digit, - or _.
// Both are expected in lower case.
func Mentions(text, word string) int {
	if word == "" {
		return 0
	}
	inWord := func(b byte) bool {
		return b == '-' || b == '_' || b < utf8.RuneSelf && (unicode.IsLetter(rune(b)) || unicode.IsDigit(rune(b)))
	}
	n := 0
	for at := 0; ; {
		i := strings.Index(text[at:], word)
		if i < 0 {
			return n
		}
		start, end := at+i, at+i+len(word)
		before := start > 0 && inWord(word[0]) && inWord(text[start-1])
		after := end < len(text) && inWord(word[len(word)-1]) && inWord(text[end])
		if !before && !after {
			n++
		}
		at = start + 1
	}
}

// RuleWrite is a rule as the owner gave it, for a page to state. Only a caller that has proved it the owner's passes
// one (Article.Rule, PagePatch.Rule).
type RuleWrite struct {
	Rule, AppliesTo, Until string
	// Replaces answers what the rules in force ask: a page the rule replaces, same:<page> when it says one again, or none.
	Replaces string
	// Proof is the owner's answer or words: the facts of a line of the page's evidence.
	Proof string
	// AboutMe is searched, with the pages, for what a replaced rule said.
	AboutMe string
}

// RuleFields is what a page says of a rule; nothing for a page that states none.
type RuleFields struct {
	Rule         string `json:"rule,omitempty"`
	AppliesTo    string `json:"applies_to,omitempty"`
	Until        string `json:"until,omitempty"`
	Status       string `json:"status,omitempty"`
	SupersededBy string `json:"superseded_by,omitempty"`
	Said         string `json:"said,omitempty"` // what proved it the owner's, a line each, oldest first
}

// RuleState is what a change made of one page's rule, to tell the owner and to undo.
type RuleState struct {
	Page   string     `json:"page"`
	Before RuleFields `json:"before"`
	After  RuleFields `json:"after"`
}

// RuleChange is what a rule write did: added, changed, replaced, ended, or confirmed (the owner said it again).
type RuleChange struct {
	Action string      `json:"action"`
	Rule   string      `json:"rule"`
	Scope  string      `json:"applies_to"`
	Until  string      `json:"until,omitempty"`
	Old    []string    `json:"old,omitempty"` // the sentences that no longer hold
	Pages  []RuleState `json:"pages"`
}

// Copy is a place that still says what a replaced rule said.
type Copy struct {
	Page string `json:"page"` // "About me" for the owner's About me
	Line string `json:"line"`
}

func ruleFields(name string, raw []byte) RuleFields {
	if raw == nil || !pagePath(name) {
		return RuleFields{}
	}
	p, err := parsePage(name, string(raw))
	if err != nil || p.Metadata.Rule == "" {
		return RuleFields{}
	}
	m := p.Metadata
	return RuleFields{Rule: m.Rule, AppliesTo: strings.Join(m.AppliesTo, ","), Until: m.Until, Status: m.Status, SupersededBy: m.SupersededBy,
		Said: strings.Join(m.Said, "\n")}
}

// rulesTouched is whether changes alter what any page says of a rule, wherever a page moves.
func rulesTouched(changes map[string]update) bool {
	count := map[RuleFields]int{}
	for name, change := range changes {
		if f := ruleFields(name, change.before); f.Rule != "" {
			count[f]++
		}
		if f := ruleFields(name, change.after); f.Rule != "" {
			count[f]--
		}
	}
	return slices.ContainsFunc(slices.Collect(maps.Values(count)), func(n int) bool { return n != 0 })
}

// ruleStates are the pages whose rule changes changed.
func ruleStates(changes map[string]update) []RuleState {
	var states []RuleState
	for _, name := range sortedKeys(changes) {
		before, after := ruleFields(name, changes[name].before), ruleFields(name, changes[name].after)
		if before != after {
			states = append(states, RuleState{Page: name, Before: before, After: after})
		}
	}
	return states
}

func checkSentence(rule string) error {
	if rule == "" || strings.TrimSpace(rule) != rule || strings.ContainsAny(rule, "\r\n\x00") || utf8.RuneCountInString(rule) > maxRuleRunes {
		return fmt.Errorf("rule is one sentence of at most %d characters", maxRuleRunes)
	}
	return nil
}

func checkUntil(until string) error {
	if _, err := time.Parse(time.DateOnly, until); until != "" && err != nil {
		return errors.New("until is a date, YYYY-MM-DD")
	}
	return nil
}

// currentRepositories are the ids a rule may apply to besides global.
func currentRepositories(pages []Page) map[string]bool {
	ids := map[string]bool{}
	for _, p := range pages {
		if p.Metadata.EntityType == "repo" && p.Metadata.Status == "current" {
			ids[p.Metadata.EntityID] = true
		}
	}
	return ids
}

func checkScope(scope string, repos map[string]bool) error {
	if scope != ScopeGlobal && !repos[scope] {
		return fmt.Errorf("applies_to is global or the id of a current repository page (repo:<id>); %q is neither", scope)
	}
	return nil
}

// checkRule is what the rule fields of a page have to say.
func checkRule(p Page, repos map[string]bool) error {
	m := p.Metadata
	switch {
	case len(m.Disputed) > maxDisputes:
		return fmt.Errorf("a page keeps at most %d disputes", maxDisputes)
	case m.Rule == "":
		if len(m.AppliesTo) > 0 || m.Until != "" {
			return errors.New("applies_to and until belong to a rule; give rule, or leave them out")
		}
		return nil
	case m.EntityType != "decision":
		return errors.New("a rule lives on a decision page of its own")
	case len(m.AppliesTo) != 1:
		return errors.New("applies_to is global or one repo:<id>")
	}
	var problems []string
	if err := checkSentence(m.Rule); err != nil {
		problems = append(problems, err.Error())
	}
	if err := checkScope(m.AppliesTo[0], repos); err != nil {
		problems = append(problems, err.Error())
	}
	if err := checkUntil(m.Until); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// checkChangedRules checks the rule fields of the changed pages among pages that have other ones than before. A change
// of status alone, which ends or restores a rule, is not checked again.
func checkChangedRules(pages []Page, changes map[string]update) error {
	repos := currentRepositories(pages)
	for _, p := range pages {
		change, ok := changes[p.Path]
		if !ok || change.after == nil {
			continue
		}
		var before Metadata
		if change.before != nil {
			old, err := parsePage(p.Path, string(change.before))
			if err != nil {
				return err
			}
			before = old.Metadata
		}
		m := p.Metadata
		if before.Rule == m.Rule && before.Until == m.Until && slices.Equal(before.AppliesTo, m.AppliesTo) {
			if len(m.Disputed) > maxDisputes {
				return fmt.Errorf("%s: a page keeps at most %d disputes", p.Path, maxDisputes)
			}
			continue
		}
		if err := checkRule(p, repos); err != nil {
			return fmt.Errorf("%s: %w", p.Path, err)
		}
	}
	return nil
}

// overBudget is the first hand-out the rules would be too many for, among those a rule of scopes goes into: all
// hand-outs for a global rule, one repository's for its own.
func overBudget(rules []Rule, day time.Time, scopes []string) error {
	affected := scopes
	if slices.Contains(scopes, ScopeGlobal) {
		affected = []string{ScopeGlobal}
		for _, r := range rules {
			if r.Scope != ScopeGlobal && !slices.Contains(affected, r.Scope) {
				affected = append(affected, r.Scope)
			}
		}
	}
	slices.Sort(affected)
	for _, scope := range affected {
		var repos []string
		if scope != ScopeGlobal {
			repos = []string{scope}
		}
		set := Select(rules, day, repos...)
		if _, left := Within(set); left == 0 {
			continue
		}
		size := 0
		for _, r := range set {
			size += handedBytes(r)
		}
		return fmt.Errorf("a hand-out takes at most %d rules and %d bytes; with this one %s would get %d rules and %d bytes: merge two or end one first. In force there: %s",
			MaxRules, MaxRuleBytes, scope, len(set), size, ruleList(set))
	}
	return nil
}

func ruleList(rules []Rule) string {
	lines := make([]string, len(rules))
	for i, r := range rules {
		lines[i] = fmt.Sprintf("%q (%s, %s)", r.Text, r.Scope, r.Page)
	}
	return strings.Join(lines, "; ")
}

// findRule is the one of rules that ref names: its page, its page's name or decision:<name>.
func findRule(rules []Rule, ref string) (Rule, bool) {
	ref = strings.TrimSpace(ref)
	name := strings.TrimPrefix(ref, "decision:")
	i := slices.IndexFunc(rules, func(r Rule) bool { return r.Page == ref || r.Name == name })
	if i < 0 {
		return Rule{}, false
	}
	return rules[i], true
}

// rulePlan is a rule write against the pages as they are.
type rulePlan struct {
	question []Rule   // the rules in force that the write has to answer: nothing is written
	also     []Change // other pages it changes: those it replaces
	old      []string // the sentences that no longer hold
	confirm  bool     // the owner said a rule again: only its proof is added
	hint     string
}

// planRule turns c's rule write into header fields and evidence of its page and the changes of what it replaces; or it
// answers with the rules in force, or turns c into a confirmation of the rule said again.
func planRule(root *os.Root, pages []Page, c *Change, now time.Time) (plan rulePlan, err error) {
	w := *c.rule
	w.Rule, w.AppliesTo, w.Until, w.Replaces = strings.Join(strings.Fields(w.Rule), " "), strings.TrimSpace(w.AppliesTo),
		strings.TrimSpace(w.Until), strings.TrimSpace(w.Replaces)
	today := now.UTC().Format(time.DateOnly)
	proof := "- " + today + " " + ownerKind + " " + strings.Join(strings.Fields(w.Proof), " ")

	target := c.Paths[0]
	var page sourcePage
	raw, err := readPage(root, target)
	switch {
	case err == nil:
		if page, err = parsePage(target, string(raw)); err != nil {
			return plan, err
		}
	case c.Operation != "upsert": // a new page is about to be made
		return plan, err
	}
	current := ruleFields(target, raw)
	if raw != nil && page.Metadata.Status != "current" {
		return plan, errors.New("this page is no longer current: record the rule on a new page")
	}
	next := current
	next.Rule = cmp.Or(w.Rule, current.Rule)
	next.AppliesTo = cmp.Or(w.AppliesTo, follow(successors(pages), current.AppliesTo))
	same, again := strings.CutPrefix(w.Replaces, "same:")
	if again && c.Operation == "patch" && (same == target || strings.TrimPrefix(same, "decision:") == pageName(target)) {
		if w.Rule != "" && w.Rule != current.Rule {
			plan.hint = "Kept this page's sentence (" + current.Rule + "); leave replaces out to change it."
		}
		next.Rule, next.AppliesTo, w.Replaces, again = current.Rule, current.AppliesTo, "", false // it keeps its sentence
	}
	switch {
	case w.Until == "none":
		next.Until = ""
	case w.Until != "":
		next.Until = w.Until
	case next.Rule != current.Rule:
		next.Until = "" // an end named for the old sentence does not end the new one
	}
	var problems []string
	if next.Rule == "" {
		problems = append(problems, "this page states no rule; give rule, the owner's rule in one sentence")
	} else if err := checkSentence(next.Rule); err != nil {
		problems = append(problems, err.Error())
	}
	scopeOK := false
	if next.AppliesTo == "" {
		problems = append(problems, "give applies_to: global for all work, or repo:<id> of a repository page")
	} else if err := checkScope(next.AppliesTo, currentRepositories(pages)); err != nil {
		problems = append(problems, err.Error())
	} else {
		scopeOK = true
	}
	if err := checkUntil(next.Until); err != nil {
		problems = append(problems, err.Error())
	}

	inForce := slices.DeleteFunc(rulesOf(pages), func(r Rule) bool { return !r.InForce(now) })
	// The rules handed out together with the new one.
	var beside []Rule
	if scopeOK {
		for _, r := range inForce {
			if next.AppliesTo == ScopeGlobal || r.Scope == ScopeGlobal || r.Scope == next.AppliesTo {
				beside = append(beside, r)
			}
		}
		slices.SortFunc(beside, func(a, b Rule) int { return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Page, b.Page)) })
		if again {
			if _, ok := findRule(inForce, same); !ok {
				problems = append(problems, fmt.Sprintf("same: names no rule in force; in force: %s", ruleList(beside)))
			}
		} else if w.Replaces != "" && w.Replaces != "none" {
			if _, ok := findRule(beside, w.Replaces); !ok {
				problems = append(problems, fmt.Sprintf("replaces names no rule in force in this scope; give a page of these, same:<page>, or none: %s", ruleList(beside)))
			}
		}
	}
	if len(problems) == 1 {
		return plan, errors.New(problems[0])
	}
	if len(problems) > 1 {
		return plan, errors.New(strings.Join(problems, "; "))
	}

	if again { // said again as another page has it: only its proof is added there
		rule, ok := findRule(inForce, same)
		if !ok {
			return plan, fmt.Errorf("same: names no rule in force; in force: %s", ruleList(beside))
		}
		if c.Operation == "patch" && (len(c.Edits) > 0 || len(c.Set) > 0 || len(c.Add) > 0) {
			return plan, fmt.Errorf("same:%s only adds the owner's words to that page; send the other edits without rule", same)
		}
		confirmed, err := readPage(root, rule.Page)
		if err != nil {
			return plan, err
		}
		said, err := parsePage(rule.Page, string(confirmed))
		if err != nil {
			return plan, err
		}
		*c = Change{Operation: "patch", Paths: []string{rule.Page}, source: c.source, owner: true, rule: c.rule, DryRun: c.DryRun,
			Message: "knowledge: the owner said a rule again", Edits: []BodyEdit{{AddSection: evidenceHeading(said.Sections), Body: proof}},
			Set: map[string]string{"last_confirmed": today}, Add: map[string][]string{"source": {ownerKind}}}
		keepSaid(c, said.Metadata.Said, w.Proof)
		plan.confirm, plan.hint = true, "Kept that page's sentence ("+rule.Text+") and added the owner's words to it."
		return plan, nil
	}

	changed := next.Rule != current.Rule || next.AppliesTo != current.AppliesTo
	if changed && w.Replaces == "" && slices.ContainsFunc(beside, func(r Rule) bool { return r.Page != target }) {
		plan.question = beside
		return plan, nil
	}
	if w.Replaces != "" && w.Replaces != "none" {
		replaced, ok := findRule(beside, w.Replaces)
		if !ok {
			return plan, fmt.Errorf("replaces names no rule in force in this scope; give a page of these, same:<page>, or none: %s", ruleList(beside))
		}
		if replaced.Page != target {
			id := page.Metadata.EntityID
			if id == "" {
				id = "decision:" + pageName(target)
			}
			plan.also = append(plan.also, Change{Operation: "patch", Paths: []string{replaced.Page},
				Set: map[string]string{"status": "superseded", "superseded_by": id}})
			plan.old = append(plan.old, replaced.Text)
		}
	}
	if current.Rule != "" && current.Rule != next.Rule {
		plan.old = append(plan.old, current.Rule)
	}
	plan.confirm = next == current && len(plan.also) == 0
	if plan.confirm {
		c.Message = "knowledge: the owner said a rule again"
		if next.Until != "" && w.Until == "" {
			plan.hint = strings.TrimSpace(plan.hint + " It still ends on " + next.Until + "; send until: none to keep it for good.")
		}
	}

	c.Set = maps.Clone(c.Set)
	if c.Set == nil {
		c.Set = map[string]string{}
	}
	c.Set["rule"], c.Set["applies_to"] = next.Rule, next.AppliesTo
	if next.Until != "" {
		c.Set["until"] = next.Until
	} else if current.Until != "" {
		c.Clear = append(c.Clear, "until")
	}
	before := page.Metadata.Said
	if next.Rule != current.Rule {
		before = nil // the old sentence's words do not prove the new one
	}
	keepSaid(c, before, w.Proof)
	if len(before) < len(page.Metadata.Said) {
		c.Remove = maps.Clone(c.Remove)
		if c.Remove == nil {
			c.Remove = map[string][]string{}
		}
		c.Remove["said"] = page.Metadata.Said
	}
	if c.Operation == "patch" { // a new page has its evidence line in its body already (Create)
		c.Edits = append(c.Edits, BodyEdit{AddSection: evidenceHeading(page.Sections), Body: proof})
		c.Set["last_confirmed"] = today
		c.Add = maps.Clone(c.Add)
		if c.Add == nil {
			c.Add = map[string][]string{}
		}
		c.Add["source"] = append(c.Add["source"], ownerKind)
	}
	return plan, nil
}

// keepSaid adds proof to what proves the rule of c's page, which had before, and keeps the newest mostQuotes.
func keepSaid(c *Change, before []string, proof string) {
	proof = strings.Join(strings.Fields(proof), " ")
	if slices.Contains(before, proof) {
		return
	}
	c.Add = maps.Clone(c.Add)
	if c.Add == nil {
		c.Add = map[string][]string{}
	}
	c.Add["said"] = []string{proof}
	if drop := len(before) - mostQuotes + 1; drop > 0 {
		c.Remove = maps.Clone(c.Remove)
		if c.Remove == nil {
			c.Remove = map[string][]string{}
		}
		c.Remove["said"] = before[:drop]
	}
}

// evidenceHeading is the heading of a page's evidence, or the one to make it under.
func evidenceHeading(sections []Section) string {
	if i := slices.IndexFunc(sections, isEvidence); i >= 0 {
		return sections[i].Heading
	}
	return "Evidence"
}

// describe is what the owner is told of a rule write that changed the pages in states.
func (p rulePlan) describe(c Change, states []RuleState, today string) *RuleChange {
	if p.confirm {
		f := RuleFields{}
		if len(states) > 0 {
			f = states[0].After
		}
		return &RuleChange{Action: "confirmed", Rule: f.Rule, Scope: f.AppliesTo, Pages: states}
	}
	i := slices.IndexFunc(states, func(s RuleState) bool { return s.Page == c.Paths[0] })
	if i < 0 {
		return nil
	}
	target := states[i]
	out := &RuleChange{Action: "changed", Rule: target.After.Rule, Scope: target.After.AppliesTo, Until: target.After.Until,
		Old: p.old, Pages: states}
	switch {
	case out.Until != "" && out.Until < today:
		out.Action = "ended"
	case len(out.Old) > 0:
		out.Action = "replaced"
	case target.Before.Rule == "":
		out.Action = "added"
	}
	return out
}

// staleCopies are the places that still say what the replaced sentences said, with own the page of the rule that replaced
// them: own and About me first, then the pages that hold most of the words that set a sentence apart, the whole sentence
// first. own is about the rule whatever it says, so there only words count that the rule no longer has. What a page's
// evidence quotes was said on its day and counts nowhere.
func staleCopies(pages []Page, own, aboutMe string, old []string) []Copy {
	type place struct {
		name  string
		lines []string
		text  string
		score int
		line  string
	}
	var lex *lexicon
	var rule string
	places := []*place{}
	for _, p := range pages {
		lex = cmp.Or(lex, p.lexicon)
		if !strings.HasPrefix(p.Path, "knowledge/") || p.Metadata.Status != "current" {
			continue
		}
		lines := []string{p.Metadata.Title, p.Metadata.Summary}
		if p.Path == own {
			rule = strings.ToLower(p.Metadata.Rule)
		} else {
			lines = append(lines, p.Metadata.Rule)
		}
		evidence := false
		for _, s := range p.Sections {
			if s.Level <= 2 {
				evidence = isEvidence(s)
			}
			if !evidence {
				lines = append(lines, strings.Split(s.Text, "\n")...)
			}
		}
		places = append(places, &place{name: p.Path, lines: lines, text: strings.ToLower(strings.Join(lines, "\n"))})
	}
	if aboutMe != "" {
		places = append(places, &place{name: "About me", lines: strings.Split(aboutMe, "\n"), text: strings.ToLower(aboutMe)})
	}
	var ownText string
	for _, p := range places {
		if p.name == own {
			ownText = p.text
			break
		}
	}
	bare := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), "") }
	for _, sentence := range old {
		var words []string
		for _, w := range lex.tokenize(sentence) {
			if utf8.RuneCountInString(w) >= 2 && strings.ContainsFunc(w, unicode.IsLetter) {
				words = append(words, w)
			}
		}
		found := map[string]int{}
		for _, w := range words {
			for _, p := range places {
				if Mentions(p.text, w) > 0 {
					found[w]++
				}
			}
		}
		// The words that name what the sentence is about are those few places have.
		rarest := func(list []string) []string {
			r := slices.DeleteFunc(slices.Clone(list), func(w string) bool { return found[w] == 0 || found[w] > max(8, len(places)/20) })
			if len(r) == 0 {
				r = slices.DeleteFunc(slices.Clone(list), func(w string) bool { return found[w] == 0 })
				slices.SortStableFunc(r, func(a, b string) int { return cmp.Compare(found[a], found[b]) })
				r = r[:min(len(r), 2)]
			}
			return r
		}
		rare := rarest(words)
		// For the rule's own page, remove words still in the new rule and restrict to words present on that page
		// before rarity filtering, so kept subject words or other pages' rare words cannot hide dropped terms.
		ownDropped := slices.DeleteFunc(slices.Clone(words), func(w string) bool { return Mentions(rule, w) > 0 || Mentions(ownText, w) == 0 })
		ownTelling := rarest(ownDropped)
		whole := bare(sentence)
		says := func(text string, words []string) int { // how many of words, and a hundred for the whole sentence
			n := 0
			for _, w := range words {
				n += min(1, Mentions(text, w))
			}
			if strings.Contains(bare(text), whole) {
				n += 100
			}
			return n
		}
		for _, p := range places {
			telling, enough := rare, max(1, min(2, len(rare)))
			if p.name == own {
				telling, enough = ownTelling, 1
			}
			score := says(p.text, telling)
			if score < enough || score <= p.score {
				continue
			}
			best := 0
			for _, line := range p.lines {
				if n := says(strings.ToLower(line), telling); n > best {
					best, p.line = n, snippet(strings.TrimSpace(line), 0, 160)
				}
			}
			p.score = score
		}
	}
	places = slices.DeleteFunc(places, func(p *place) bool { return p.score == 0 })
	first := []string{"About me", own}
	slices.SortStableFunc(places, func(a, b *place) int {
		return cmp.Or(cmp.Compare(slices.Index(first, b.name), slices.Index(first, a.name)), cmp.Compare(b.score, a.score))
	})
	out := []Copy{}
	for _, p := range places[:min(len(places), mostCopies)] {
		out = append(out, Copy{Page: p.name, Line: p.line})
	}
	return out
}

// EndRule ends the rule of page, as the owner does in Settings.
func (e *Engine) EndRule(ctx context.Context, page, source string) (ChangeResult, error) {
	return e.setRules(ctx, "knowledge: the owner ended a rule", source, []string{page}, func(_ string, f RuleFields) (RuleFields, error) {
		if f.Rule == "" || f.Status != "current" {
			return f, errors.New("this rule is not in force")
		}
		f.Status = "deprecated"
		return f, nil
	})
}

// RestoreRule brings an ended rule back into force; an end date it has passed goes.
func (e *Engine) RestoreRule(ctx context.Context, page, source string) (ChangeResult, error) {
	today := e.now().UTC().Format(time.DateOnly)
	return e.setRules(ctx, "knowledge: the owner restored a rule", source, []string{page}, func(_ string, f RuleFields) (RuleFields, error) {
		expired := f.Until != "" && f.Until < today
		if f.Rule == "" || f.Status != "deprecated" && !expired {
			return f, errors.New("this rule is not ended")
		}
		if expired {
			f.Until = ""
		}
		f.Status, f.SupersededBy = "current", ""
		return f, nil
	})
}

// ClearRuleDispute removes open disputes from an active standing rule while keeping the rule and its body intact.
// It returns the cleared dispute notes so the owner can undo the action.
func (e *Engine) ClearRuleDispute(ctx context.Context, page, source string) ([]string, ChangeResult, error) {
	today := e.now().UTC().Format(time.DateOnly)
	var cleared []string
	res, err := e.patchRuleDispute(ctx, "knowledge: the owner kept a disputed rule", source, page, func(p sourcePage) (Change, error) {
		cleared = nil
		if p.Metadata.Rule == "" || p.Metadata.Status != "current" || p.Metadata.Until != "" && p.Metadata.Until < today {
			return Change{}, errors.New("this rule is not in force")
		}
		if len(p.Metadata.Disputed) == 0 {
			return Change{}, errors.New("this rule is not disputed")
		}
		cleared = slices.Clone(p.Metadata.Disputed)
		return Change{Operation: "patch", Paths: []string{page}, Clear: []string{"disputed"}}, nil
	})
	if err != nil {
		return nil, res, err
	}
	return cleared, res, nil
}

// RestoreRuleDispute restores previously cleared dispute notes on an active rule that has not changed since.
func (e *Engine) RestoreRuleDispute(ctx context.Context, page string, disputed []string, source string) (ChangeResult, error) {
	clean, err := cleanDisputes(disputed)
	if err != nil {
		return ChangeResult{}, err
	}
	today := e.now().UTC().Format(time.DateOnly)
	return e.patchRuleDispute(ctx, "knowledge: the owner restored a rule dispute", source, page, func(p sourcePage) (Change, error) {
		if p.Metadata.Rule == "" || p.Metadata.Status != "current" || p.Metadata.Until != "" && p.Metadata.Until < today || len(p.Metadata.Disputed) > 0 {
			return Change{}, ErrRuleChangedSince
		}
		return Change{Operation: "patch", Paths: []string{page}, Add: map[string][]string{"disputed": clean}}, nil
	})
}

func cleanDisputes(raw []string) ([]string, error) {
	if len(raw) == 0 || len(raw) > maxDisputes {
		return nil, fmt.Errorf("disputed takes 1 to %d notes", maxDisputes)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		note := strings.TrimSpace(item)
		if note == "" || strings.ContainsAny(note, "\r\n\x00") || utf8.RuneCountInString(note) > maxDisputeRunes*2 {
			return nil, fmt.Errorf("each dispute is one line of at most %d characters", maxDisputeRunes*2)
		}
		if !slices.Contains(out, note) {
			out = append(out, note)
		}
	}
	return out, nil
}

func (e *Engine) patchRuleDispute(ctx context.Context, message, source, page string, build func(sourcePage) (Change, error)) (ChangeResult, error) {
	if !pagePath(page) || !strings.HasPrefix(page, "knowledge/") {
		return ChangeResult{}, errors.New("a rule lives on a knowledge page")
	}
	opts := TransactionOptions{source: source, Message: message, owner: true}
	return e.transact(ctx, opts, func(ctx context.Context, r repo, root *os.Root, _ *ChangeResult) (map[string]update, error) {
		raw, err := readPage(root, page)
		if err != nil {
			return nil, errors.New("this rule's page is gone")
		}
		p, err := parsePage(page, string(raw))
		if err != nil {
			return nil, err
		}
		edit, err := build(p)
		if err != nil {
			return nil, err
		}
		changes, err := planChanges(root, edit, e.now())
		if err != nil {
			return nil, err
		}
		corpus, err := e.indexed(ctx, r)
		if err != nil {
			return nil, err
		}
		if _, err := verifyChanges(ctx, corpus, changes, Change{Operation: "patch", Paths: []string{page}, source: source}, r.Path, e.now()); err != nil {
			return nil, err
		}
		return changes, planRegistry(root, changes)
	})
}

// ErrRuleChangedSince refuses an undo of a rule that changed again since.
var ErrRuleChangedSince = errors.New("the rule changed again since; end it or change it instead")

// UndoRule puts back what the rule fields of the pages in states said before that change, and nothing else of them.
func (e *Engine) UndoRule(ctx context.Context, states []RuleState, source string) (ChangeResult, error) {
	pages := make([]string, len(states))
	before := map[string]RuleState{}
	for i, s := range states {
		pages[i], before[s.Page] = s.Page, s
	}
	return e.setRules(ctx, "knowledge: the owner undid a rule change", source, pages, func(page string, f RuleFields) (RuleFields, error) {
		s := before[page]
		now, then := f, s.After
		now.Said, then.Said = "", ""
		if now != then {
			return f, ErrRuleChangedSince
		}
		back := s.Before
		if back.Rule == "" { // the page stated no rule before: it keeps its status
			back.Status, back.SupersededBy = f.Status, f.SupersededBy
		}
		return back, nil
	})
}

// setRules is the owner's own change of the rule fields of pages, outside a write of their content.
func (e *Engine) setRules(ctx context.Context, message, source string, pages []string, next func(string, RuleFields) (RuleFields, error)) (ChangeResult, error) {
	if len(pages) == 0 {
		return ChangeResult{}, errors.New("no rule to change")
	}
	for _, page := range pages {
		if !pagePath(page) || !strings.HasPrefix(page, "knowledge/") {
			return ChangeResult{}, errors.New("a rule lives on a knowledge page")
		}
	}
	opts := TransactionOptions{source: source, Message: message, owner: true}
	return e.transact(ctx, opts, func(ctx context.Context, r repo, root *os.Root, _ *ChangeResult) (map[string]update, error) {
		changes := map[string]update{}
		var scopes []string
		for _, page := range pages {
			raw, err := readPage(root, page)
			if errors.Is(err, fs.ErrNotExist) || err != nil {
				return nil, errors.New("this rule's page is gone")
			}
			current := ruleFields(page, raw)
			want, err := next(page, current)
			if err != nil {
				return nil, err
			}
			one, err := planChanges(root, ruleEdit(page, current, want), e.now())
			if err != nil {
				return nil, err
			}
			maps.Copy(changes, one)
			if want.AppliesTo != "" {
				scopes = append(scopes, want.AppliesTo)
			}
		}
		corpus, err := e.indexed(ctx, r)
		if err != nil {
			return nil, err
		}
		overlay, err := verifyChanges(ctx, corpus, changes, Change{Operation: "patch", Paths: pages, source: source}, r.Path, e.now())
		if err != nil {
			return nil, err
		}
		if err := overBudget(rulesOf(overlay), e.now(), scopes); err != nil {
			return nil, err
		}
		return changes, planRegistry(root, changes)
	})
}

// ruleEdit writes f into page's header, which says now.
func ruleEdit(page string, now, f RuleFields) Change {
	c := Change{Operation: "patch", Paths: []string{page}, Set: map[string]string{}}
	if f.Said != now.Said {
		list := func(s string) []string { return strings.FieldsFunc(s, func(r rune) bool { return r == '\n' }) }
		if f.Said == "" {
			c.Clear = append(c.Clear, "said")
		} else {
			c.Remove, c.Add = map[string][]string{"said": list(now.Said)}, map[string][]string{"said": list(f.Said)}
		}
	}
	put := func(key, value string) {
		if value != "" {
			c.Set[key] = value
		} else {
			c.Clear = append(c.Clear, key)
		}
	}
	put("rule", f.Rule)
	put("applies_to", f.AppliesTo)
	put("until", f.Until)
	if f.Status != "" {
		put("status", f.Status)
		put("superseded_by", f.SupersededBy)
	}
	return c
}
