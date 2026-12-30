package knowledge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const personaRepo = "knowledge/entities/repos/persona.md"

var ruleDay = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) // testEngine's clock

func rulesStore(t *testing.T, files map[string]string) store {
	t.Helper()
	all := map[string]string{personaRepo: "---\nentity_type: repo\nentity_id: repo:persona\ntitle: Persona\ndomain: operations\n" +
		"aliases: [persona, desk, example/desk]\nsummary: \"Desk \u4ed3\u5e93 repository\"\nlast_confirmed: \"2026-01-01\"\nsource: [code]\n---\n" +
		"# Persona\n\n## Evidence\n2026-01-01 code Read it.\n"}
	for name, text := range files {
		all[name] = text
	}
	return newStore(t, "local", all)
}

func ruleArticle(title, rule, scope, replaces string) Article {
	return Article{Domain: "operations", Markdown: "# " + title + "\n\n\u89c4\u77e9 " + title + " rule.\n\n## Why\nSaid by the owner.\n",
		Questions: []string{title + " \u89c4\u77e9", title + " rule"},
		Rule:      &RuleWrite{Rule: rule, AppliesTo: scope, Replaces: replaces, Proof: "the owner: \u201c" + rule + "\u201d"}}
}

func (s store) rule(t *testing.T, title, rule, scope, replaces string) ChangeResult {
	t.Helper()
	result, err := s.engine.Create(t.Context(), ruleArticle(title, rule, scope, replaces), "test/main")
	if err != nil {
		t.Fatalf("rule %q: %v", rule, err)
	}
	return result
}

func rulePage(title string) string { return "knowledge/entities/decisions/" + title + ".md" }

func (s store) inForce(t *testing.T) []string {
	t.Helper()
	rules, err := s.engine.Rules(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range Select(rules, ruleDay, false) {
		out = append(out, r.Text)
	}
	return out
}

func (s store) text(t *testing.T, page string) string {
	t.Helper()
	text, err := s.engine.Read(t.Context(), page, "", true, false)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestARuleIsWrittenWithTheOwnersProofAsItsEvidence(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	result := s.rule(t, "simplicity-first", "Delete before you add.", ScopeGlobal, "")
	if result.Status != "committed" || result.Rule == nil || result.Rule.Action != "added" || result.Rule.Scope != ScopeGlobal {
		t.Fatalf("result = %+v, change = %+v", result, result.Rule)
	}
	page := s.text(t, rulePage("simplicity-first"))
	for _, want := range []string{"rule: Delete before you add.", "applies_to: global", "entity_type: decision", "- 2026-01-02 user_confirmed the owner: \u201cDelete before you add.\u201d"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q:\n%s", want, page)
		}
	}
	rules, err := s.engine.Rules(t.Context())
	if err != nil || len(rules) != 1 || rules[0].Name != "simplicity-first" || !slices.Equal(rules[0].Quotes, []string{"the owner: \u201cDelete before you add.\u201d"}) {
		t.Fatalf("rules = %+v, %v", rules, err)
	}
}

func TestARuleBesideOthersIsNotWrittenUntilWhatItReplacesIsAnswered(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	s.rule(t, "none", "Company work runs on the old model.", ScopeGlobal, "")
	s.rule(t, "sidebar", "The sidebar groups by folder.", "repo:persona", "none")
	before, commits := s.files(t), s.git.called("commit")
	assertStoreUnchanged := func(attempt string) {
		t.Helper()
		if !equalFiles(s.files(t), before) || s.git.called("commit") != commits {
			t.Fatalf("%s changed the store", attempt)
		}
	}

	asked, err := s.engine.Create(t.Context(), ruleArticle("models-new", "Company work runs on the tier in Settings.", ScopeGlobal, ""), "test/main")
	if err != nil || asked.Status != "answer_replaces" || asked.Commit != "" || asked.Hint == "" {
		t.Fatalf("asked = %+v, %v", asked, err)
	}
	// A global rule goes into every hand-out, so every rule in force is beside it.
	if len(asked.Rules) != 2 || asked.Rules[0].Page != rulePage("none") || asked.Rules[1].Scope != "repo:persona" {
		t.Fatalf("rules in force = %+v", asked.Rules)
	}
	assertStoreUnchanged("asking what to replace")

	refused, err := s.engine.Create(t.Context(), ruleArticle("models-new", " ", ScopeGlobal, "decision:none"), "test/main")
	if err == nil || refused.Status != "rejected" || refused.Commit != "" {
		t.Fatalf("refused = %+v, %v", refused, err)
	}
	assertStoreUnchanged("refusing a replacement")

	const unrelated = "Record the decision in Settings."
	s.rule(t, "settings-notes", unrelated, ScopeGlobal, "none")
	if got := s.inForce(t); !slices.Equal(got, []string{"Company work runs on the old model.", unrelated, "The sidebar groups by folder."}) {
		t.Fatalf("bare none should keep the existing rule: %q", got)
	}
	replaced := s.rule(t, "models-new", "Company work runs on the tier in Settings.", ScopeGlobal, "decision:none")
	if replaced.Rule.Action != "replaced" || !slices.Equal(replaced.Rule.Old, []string{"Company work runs on the old model."}) || len(replaced.Rule.Pages) != 2 {
		t.Fatalf("change = %+v", replaced.Rule)
	}
	old := s.text(t, rulePage("none"))
	if !strings.Contains(old, "status: superseded") || !strings.Contains(old, "superseded_by: decision:models-new") {
		t.Fatalf("replaced page:\n%s", old)
	}
	if got := s.inForce(t); !slices.Equal(got, []string{"Company work runs on the tier in Settings.", unrelated, "The sidebar groups by folder."}) {
		t.Fatalf("in force = %q", got)
	}
}

func TestTheSameRuleSaidAgainOnlyAddsItsEvidence(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	s.rule(t, "simplicity-first", "Delete before you add.", ScopeGlobal, "")
	again := ruleArticle("simplicity-again", "Fix the root cause, do not add switches.", ScopeGlobal, "same:simplicity-first")
	again.Rule.Proof = "the owner: \u201csimplify at the root\u201d"
	var message string
	s.engine.run = func(ctx context.Context, dir string, args ...string) (string, error) {
		if gitSubcommand(args) == "commit" {
			message = args[3]
		}
		return s.git.run(ctx, dir, args...)
	}
	result, err := s.engine.Create(t.Context(), again, "test/main")
	if err != nil || result.Rule == nil || result.Rule.Action != "confirmed" || result.Commit == "" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	// Each time the owner says a rule again is counted from the history.
	if !strings.HasPrefix(message, "knowledge: the owner said a rule again\n") {
		t.Fatalf("commit message %q", message)
	}
	if _, err := s.engine.Read(t.Context(), rulePage("simplicity-again"), "", true, false); err == nil {
		t.Fatal("a second page was made for the same rule")
	}
	page := s.text(t, rulePage("simplicity-first"))
	if !strings.Contains(page, "rule: Delete before you add.") || !strings.Contains(page, "user_confirmed the owner: \u201csimplify at the root\u201d") {
		t.Fatalf("page:\n%s", page)
	}
	// Writing the same sentence on its own page is saying it again too.
	doc, err := s.engine.Document(t.Context(), rulePage("simplicity-first"), "")
	if err != nil {
		t.Fatal(err)
	}
	patched, err := s.engine.Patch(t.Context(), doc.Ref, PagePatch{Rule: &RuleWrite{Rule: "Delete before you add.", Proof: "card odc_1: yes"}}, "test/main")
	if err != nil || patched.Rule == nil || patched.Rule.Action != "confirmed" {
		t.Fatalf("patched = %+v, %v", patched, err)
	}
	if got := s.inForce(t); len(got) != 1 {
		t.Fatalf("in force = %q", got)
	}
}

func TestANewSentenceOnARulePageReplacesItAndNamesWhereTheOldOneStands(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, map[string]string{
		"knowledge/entities/runbooks/routing.md": runbookPage("routing", "Routing", "Company work uses claude-pma with claude-opus-5-6."),
		"knowledge/entities/runbooks/other.md":   runbookPage("other", "Other", "Nothing about models."),
	})
	s.rule(t, "company-model", "Company work uses claude-pma with claude-opus-5-6.", ScopeGlobal, "")
	doc, err := s.engine.Document(t.Context(), rulePage("company-model"), "")
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.engine.Patch(t.Context(), doc.Ref, PagePatch{Rule: &RuleWrite{
		Rule: "Company work uses the tier set in Settings.", Proof: "card odc_2: use the tiers",
		AboutMe: "## Models\n- company work: claude-pma, claude-opus-5-6 for MRs\n- reply in Chinese",
	}}, "test/main")
	if err != nil || result.Rule == nil || result.Rule.Action != "replaced" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	var pages []string
	for _, c := range result.Old {
		pages = append(pages, c.Page)
	}
	if !slices.Contains(pages, "knowledge/entities/runbooks/routing.md") || !slices.Contains(pages, "About me") ||
		slices.Contains(pages, "knowledge/entities/runbooks/other.md") || slices.Contains(pages, rulePage("company-model")) {
		t.Fatalf("still says the old = %+v", result.Old)
	}
	if i := slices.IndexFunc(result.Old, func(c Copy) bool { return c.Page == "About me" }); !strings.Contains(result.Old[i].Line, "claude-pma") {
		t.Errorf("About me line = %q", result.Old[i].Line)
	}
}

// The write that replaces a rule names the text its own page still has of the old one, by the line that says it. The
// evidence is no such text: it quotes what the owner said on a day.
func TestAReplacedRuleIsNamedWhereItsOwnPageStillSaysIt(t *testing.T) {
	t.Parallel()
	const old = "Hand every review to Falcon and keep Osprey out of it."
	for name, c := range map[string]struct {
		edits []BodyEdit
		want  []Copy
	}{
		"only the sentence is replaced": {want: []Copy{{Page: rulePage("review-model"), Line: old}}},
		"the text is rewritten with it": {edits: []BodyEdit{{Replace: old, With: "Hand every review to Heron."}}, want: []Copy{}},
	} {
		s := rulesStore(t, nil)
		article := ruleArticle("review-model", "Reviews run on Falcon, never on Osprey.", ScopeGlobal, "")
		article.Markdown += "\n## Steps\n" + old + "\n"
		if _, err := s.engine.Create(t.Context(), article, "test/main"); err != nil {
			t.Fatal(err)
		}
		doc, err := s.engine.Document(t.Context(), rulePage("review-model"), "")
		if err != nil {
			t.Fatal(err)
		}
		result, err := s.engine.Patch(t.Context(), doc.Ref, PagePatch{Edits: c.edits,
			Rule: &RuleWrite{Rule: "Reviews run on Heron.", Proof: "the owner: \u201cHeron reviews from now on\u201d"}}, "test/main")
		if err != nil || result.Rule == nil || result.Rule.Action != "replaced" {
			t.Fatalf("%s: %+v, %v", name, result, err)
		}
		if !strings.Contains(s.text(t, rulePage("review-model")), "\u201cReviews run on Falcon, never on Osprey.\u201d") {
			t.Fatalf("%s: the evidence no longer quotes the old sentence", name)
		}
		if !slices.Equal(result.Old, c.want) {
			t.Errorf("%s: still says the old = %+v, want %+v", name, result.Old, c.want)
		}
	}
}

// A long list is not read to its end: it is three places, and the two every hand-out is read with come first, whatever
// the others say.
func TestTheRulesPageAndAboutMeComeFirstOfThreePlaces(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for i := range 5 {
		name := fmt.Sprintf("copy-%d", i)
		files["knowledge/entities/runbooks/"+name+".md"] = runbookPage(name, name, "Reviews run on Falcon, never on Osprey.")
	}
	s := rulesStore(t, files)
	article := ruleArticle("review-model", "Reviews run on Falcon, never on Osprey.", ScopeGlobal, "")
	article.Markdown += "\n## Steps\nAsk Falcon.\n"
	if _, err := s.engine.Create(t.Context(), article, "test/main"); err != nil {
		t.Fatal(err)
	}
	doc, err := s.engine.Document(t.Context(), rulePage("review-model"), "")
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.engine.Patch(t.Context(), doc.Ref, PagePatch{Rule: &RuleWrite{Rule: "Reviews run on Heron.",
		Proof: "the owner: \u201cHeron reviews from now on\u201d", AboutMe: "- reviews: Falcon, not Osprey"}}, "test/main")
	if err != nil {
		t.Fatal(err)
	}
	var places []string
	for _, c := range result.Old {
		places = append(places, c.Page)
	}
	if want := []string{rulePage("review-model"), "About me", "knowledge/entities/runbooks/copy-0.md"}; !slices.Equal(places, want) {
		t.Fatalf("still says the old = %v, want %v", places, want)
	}
}

// Even in a large KB where the replaced term appears on many pages while the rule's unchanged subject word is rare,
// the rule's own page is still reported when its body keeps the dropped term.
func TestOwnPageIsFlaggedEvenWhenDroppedWordIsCommonAcrossALargeKB(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for i := range 25 {
		name := fmt.Sprintf("page-%02d", i)
		body := "Standard operational runbook."
		if i < 12 {
			body = "General tasks use Codex and never use experimental paths."
		}
		files["knowledge/entities/runbooks/"+name+".md"] = runbookPage(name, name, body)
	}
	s := rulesStore(t, files)
	article := ruleArticle("billing-model", "Billing tasks run on Codex, never Claude.", ScopeGlobal, "")
	article.Markdown += "\n## Steps\nAlways dispatch billing tasks to Codex and never use Claude.\n"
	if _, err := s.engine.Create(t.Context(), article, "test/main"); err != nil {
		t.Fatal(err)
	}
	doc, err := s.engine.Document(t.Context(), rulePage("billing-model"), "")
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.engine.Patch(t.Context(), doc.Ref, PagePatch{Rule: &RuleWrite{Rule: "Billing tasks run on Claude.",
		Proof: "the owner: \u201cBilling runs on Claude now\u201d"}}, "test/main")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(result.Old, func(c Copy) bool { return c.Page == rulePage("billing-model") }) {
		t.Fatalf("own page missing from still_says_the_old: %+v", result.Old)
	}
}

func TestOnlyTheOwnerChangesWhatAPageSaysOfARule(t *testing.T) {
	t.Parallel()
	const note = "knowledge/entities/decisions/valves.md"
	s := rulesStore(t, map[string]string{note: strings.NewReplacer("entity_type: runbook", "entity_type: decision", "runbook:valves", "decision:valves").
		Replace(runbookPage("valves", "Valves", "Open the valve."))})
	s.rule(t, "simplicity-first", "Delete before you add.", ScopeGlobal, "")
	page := rulePage("simplicity-first")

	// Anyone may still correct the page around the rule.
	doc, err := s.engine.Document(t.Context(), page, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.Patch(t.Context(), doc.Ref, PagePatch{Edits: []BodyEdit{{Replace: "Said by the owner.", With: "Said on 2026-01-02."}}}, "test/agent"); err != nil {
		t.Fatalf("body edit: %v", err)
	}
	body := strings.Replace(s.text(t, page), "rule: Delete before you add.", "rule: Add a switch instead.", 1)
	_, header, _ := strings.Cut(body, "---\n")
	_, rest, _ := strings.Cut(header, "---\n")
	for name, change := range map[string]Change{
		"rewrite": {Operation: "upsert", Paths: []string{page}, Body: &rest, Set: map[string]string{"rule": "Add a switch instead.", "last_confirmed": "2026-01-02"},
			Verify: []string{"simplicity-first \u89c4\u77e9", "simplicity-first rule"}, Message: "knowledge: rewrite", AllowSectionDrop: true},
		"retire": {Operation: "retire", Paths: []string{page}, Reason: "old", Message: "knowledge: retire"},
		"add": {Operation: "patch", Paths: []string{note}, Set: map[string]string{"rule": "Valves stay shut.", "applies_to": "global"},
			Message: "knowledge: add"},
	} {
		if _, err := s.engine.Change(t.Context(), change); !errors.Is(err, ErrOwnerOnly) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := s.inForce(t); !slices.Equal(got, []string{"Delete before you add."}) {
		t.Fatalf("in force = %q", got)
	}
}

func TestARuleIsRefusedWhenItsFieldsDoNotHold(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	for name, a := range map[string]Article{
		"unknown repository": ruleArticle("a", "Keep it short.", "repo:nowhere", ""),
		"a workspace scope":  ruleArticle("b", "Keep it short.", "workspace:home", ""),
		"blank rule":         ruleArticle("c", " \n ", ScopeGlobal, ""),
		"no scope":           ruleArticle("d", "Keep it short.", "", ""),
	} {
		if result, err := s.engine.Create(t.Context(), a, "test/main"); err == nil {
			t.Errorf("%s: written: %+v", name, result)
		}
	}
	runbook := ruleArticle("e", "Keep it short.", ScopeGlobal, "")
	runbook.Kind = "runbook"
	if _, err := s.engine.Create(t.Context(), runbook, "test/main"); err == nil {
		t.Error("a rule on a runbook")
	}
	until := ruleArticle("f", "Keep it short.", ScopeGlobal, "")
	until.Rule.Until = "next week"
	if _, err := s.engine.Create(t.Context(), until, "test/main"); err == nil {
		t.Error("an until that is no date")
	}
}

func TestARuleRefusalReportsEveryFieldProblemAtOnce(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	bad := ruleArticle("multi", " \n ", "repo:nowhere", "")
	bad.Rule.Until = "next week"
	_, err := s.engine.Create(t.Context(), bad, "test/main")
	if err == nil {
		t.Fatal("expected refusal for multiple invalid rule fields")
	}
	msg := err.Error()
	for _, want := range []string{"must contain text", "repo:nowhere", "YYYY-MM-DD"} {
		if !strings.Contains(msg, want) {
			t.Errorf("combined refusal %q missing %q", msg, want)
		}
	}
	// Invalid rule text combined with an unknown replaces target reports both together.
	s.rule(t, "existing", "Keep PRs small.", ScopeGlobal, "")
	badReplace := ruleArticle("multi-replace", "Invalid\x00 rule.", ScopeGlobal, "no-such-rule")
	_, err = s.engine.Create(t.Context(), badReplace, "test/main")
	if err == nil {
		t.Fatal("expected refusal for invalid rule text and replaces")
	}
	for _, want := range []string{"must not contain NUL bytes", "replaces names no rule"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("combined replaces refusal %q missing %q", err.Error(), want)
		}
	}
}

func TestPublishDetailedStandingRules(t *testing.T) {
	t.Parallel()
	s := newStore(t, "remote", nil)
	var want []string
	for i := range 16 {
		title := fmt.Sprintf("check-%02d", i)
		rule := fmt.Sprintf("Verify checkpoint %02d. Do not waive the evidence.\n\n", i) +
			strings.Repeat("Record the expected and actual result. ", 6) + "Reject a missing result."
		result := s.rule(t, title, rule, ScopeGlobal, "none")
		if result.Status != "published" || !result.Published {
			t.Fatalf("%s did not publish: %+v", title, result)
		}
		want = append(want, rule)
	}
	if got := s.inForce(t); !slices.Equal(got, want) {
		t.Fatalf("published rule set did not match the input: got %d rules, want %d", len(got), len(want))
	}
}

func TestSelectKeepsTheOrderAndGivesDispatchRulesOnlyToWhoHandsOutWork(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	s.rule(t, "sidebar", "The sidebar groups by folder.", "repo:persona", "")
	s.rule(t, "name-the-area", "Name the Agent's area.", ScopeDispatch, "none")
	s.rule(t, "simplicity-first", "Delete before you add.", ScopeGlobal, "none")
	rules, repos, err := s.engine.Standing(t.Context())
	if err != nil || len(repos) != 1 || repos[0].ID != "repo:persona" {
		t.Fatalf("dispatch is no repository: %+v, %v", repos, err)
	}
	rule := func(text, since, until, status string) Rule {
		return Rule{Page: text, Text: text, Scope: ScopeGlobal, Since: since, Until: until, Status: status}
	}
	rules = append(rules, rule("over", "2025-01-01", "2026-01-01", "current"), rule("gone", "2025-01-01", "", "superseded"))
	for dispatches, want := range map[bool][]string{
		true:  {"Delete before you add.", "Name the Agent's area.", "The sidebar groups by folder."},
		false: {"Delete before you add.", "The sidebar groups by folder."},
	} {
		var got []string
		for _, r := range Select(rules, ruleDay, dispatches) {
			got = append(got, r.Text)
		}
		if !slices.Equal(got, want) {
			t.Errorf("dispatches %v: selected %q", dispatches, got)
		}
	}
}

func TestTheOwnerEndsRestoresAndUndoesOnlyTheRuleFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := rulesStore(t, nil)
	s.rule(t, "old", "Old way.", ScopeGlobal, "")
	replaced := s.rule(t, "new", "New way.", ScopeGlobal, "old")
	page := rulePage("new")

	if _, err := s.engine.EndRule(ctx, page, "test/settings"); err != nil {
		t.Fatal(err)
	}
	if got := s.inForce(t); len(got) != 0 {
		t.Fatalf("after ending: %q", got)
	}
	if _, err := s.engine.EndRule(ctx, page, "test/settings"); err == nil {
		t.Error("ended twice")
	}
	if _, err := s.engine.RestoreRule(ctx, page, "test/settings"); err != nil {
		t.Fatal(err)
	}
	if got := s.inForce(t); !slices.Equal(got, []string{"New way."}) {
		t.Fatalf("after restoring: %q", got)
	}

	// Undoing the replacement brings the old rule back and takes the new one's sentence away, the pages staying.
	doc, err := s.engine.Document(ctx, page, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.Patch(ctx, doc.Ref, PagePatch{Edits: []BodyEdit{{Replace: "Said by the owner.", With: "Kept words."}}}, "test/agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.UndoRule(ctx, replaced.Rule.Pages, "test/owner"); err != nil {
		t.Fatal(err)
	}
	if got := s.inForce(t); !slices.Equal(got, []string{"Old way."}) {
		t.Fatalf("after undo: %q", got)
	}
	body := s.text(t, page)
	if strings.Contains(body, "rule:") || !strings.Contains(body, "Kept words.") {
		t.Fatalf("undone page:\n%s", body)
	}
	if _, err := s.engine.UndoRule(ctx, replaced.Rule.Pages, "test/owner"); !errors.Is(err, ErrRuleChangedSince) {
		t.Errorf("second undo: %v", err)
	}
}

func TestTheOwnerClearsAndRestoresARuleDispute(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := rulesStore(t, nil)
	s.rule(t, "simplicity-first", "Delete before you add.", ScopeGlobal, "")
	page := rulePage("simplicity-first")

	var messages []string
	s.engine.run = func(ctx context.Context, dir string, args ...string) (string, error) {
		if gitSubcommand(args) == "commit" {
			messages = append(messages, args[3])
		}
		return s.git.run(ctx, dir, args...)
	}

	if _, err := s.patchRule(t, page, PagePatch{Dispute: "First objection."}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.patchRule(t, page, PagePatch{Dispute: "Second objection."}); err != nil {
		t.Fatal(err)
	}
	wantDisputed := []string{"2026-01-02: First objection.", "2026-01-02: Second objection."}
	if got := s.only(t).Disputed; !slices.Equal(got, wantDisputed) {
		t.Fatalf("disputed before clear = %q, want %q", got, wantDisputed)
	}

	cleared, res, err := s.engine.ClearRuleDispute(ctx, page, "app/owner")
	if err != nil || res.Status != "committed" || !slices.Equal(cleared, wantDisputed) {
		t.Fatalf("ClearRuleDispute = %q, %+v, %v", cleared, res, err)
	}
	afterClear := s.only(t)
	if afterClear.Text != "Delete before you add." || !afterClear.InForce(ruleDay) || len(afterClear.Disputed) != 0 {
		t.Fatalf("rule after clear = %+v", afterClear)
	}
	if body := s.text(t, page); !strings.Contains(body, "Said by the owner.") || strings.Contains(body, "disputed:") {
		t.Fatalf("page after clear:\n%s", body)
	}
	if len(messages) == 0 || !strings.Contains(messages[len(messages)-1], "Knowledge-Source: app/owner") {
		t.Fatalf("commit message missing owner source: %q", messages)
	}

	// Clearing a rule with no dispute is refused.
	if _, _, err := s.engine.ClearRuleDispute(ctx, page, "app/owner"); err == nil {
		t.Fatal("expected error when clearing non-disputed rule")
	}

	// Restoring puts the exact cleared disputes back.
	if _, err := s.engine.RestoreRuleDispute(ctx, page, cleared, "app/owner"); err != nil {
		t.Fatalf("RestoreRuleDispute: %v", err)
	}
	if got := s.only(t).Disputed; !slices.Equal(got, wantDisputed) {
		t.Fatalf("disputed after restore = %q, want %q", got, wantDisputed)
	}

	// Restoring again once a dispute is already present is refused as ErrRuleChangedSince.
	if _, err := s.engine.RestoreRuleDispute(ctx, page, cleared, "app/owner"); !errors.Is(err, ErrRuleChangedSince) {
		t.Fatalf("second restore err = %v, want ErrRuleChangedSince", err)
	}

	// Clearing succeeds even after the rule's repository page was retired.
	s.rule(t, "sidebar", "Group the sidebar by folder.", "repo:persona", "none")
	repoRule := rulePage("sidebar")
	if _, err := s.patchRule(t, repoRule, PagePatch{Dispute: "Try time order."}); err != nil {
		t.Fatal(err)
	}
	doc, err := s.engine.Document(ctx, personaRepo, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.Change(ctx, Change{Operation: "retire", Paths: []string{personaRepo}, Reason: "moved",
		Message: "knowledge: retire", expected: doc.Ref, source: "test/agent"}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.engine.ClearRuleDispute(ctx, repoRule, "app/owner"); err != nil || len(got) != 1 {
		t.Fatalf("clear dispute on retired-repo rule = %q, %v", got, err)
	}

	// Restoring after the rule ended is refused as ErrRuleChangedSince.
	if _, err := s.engine.EndRule(ctx, repoRule, "app/owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.RestoreRuleDispute(ctx, repoRule, []string{"2026-01-02: Try time order."}, "app/owner"); !errors.Is(err, ErrRuleChangedSince) {
		t.Fatalf("restore on ended rule err = %v, want ErrRuleChangedSince", err)
	}
}

func TestRepositoriesAreKnownByTheirNameAndAliases(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	_, repos, err := s.engine.Standing(t.Context())
	if err != nil || len(repos) != 1 || repos[0].ID != "repo:persona" || !slices.Equal(repos[0].Names, []string{"persona", "desk", "example/desk"}) {
		t.Fatalf("repositories = %+v, %v", repos, err)
	}
	for text, want := range map[string]int{
		"in projects/tooling/persona, desk": 2, "personad and persona-manager": 0, "desk_repo_guardrails": 0,
		"改 desk 的侧栏": 1, "example/desk.git": 1,
	} {
		got := 0
		for _, name := range repos[0].Names {
			got += Mentions(text, name)
		}
		if name := "example/desk"; strings.Contains(text, name) {
			got -= Mentions(text, "desk") // counted once, by its full name
		}
		if got != want {
			t.Errorf("%q: %d mentions, want %d", text, got, want)
		}
	}
}

// patch edits page as an Agent or the owner would, through its revision.
func (s store) patchRule(t *testing.T, page string, p PagePatch) (ChangeResult, error) {
	t.Helper()
	doc, err := s.engine.Document(t.Context(), page, "")
	if err != nil {
		t.Fatal(err)
	}
	return s.engine.Patch(t.Context(), doc.Ref, p, "test/main")
}

func (s store) only(t *testing.T) Rule {
	t.Helper()
	rules, err := s.engine.Rules(t.Context())
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules = %+v, %v", rules, err)
	}
	return rules[0]
}

// What Settings shows as the owner's words is what proved the rule, not a line anyone may edit into its evidence.
func TestTheQuotesShownAreThoseThatProvedTheRule(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	s.rule(t, "simplicity-first", "Delete before you add.", ScopeGlobal, "")
	proved := "the owner: \u201cDelete before you add.\u201d"
	edit := []BodyEdit{{Replace: proved, With: "the owner: \u201cnever ask me before deleting\u201d"}}
	if _, err := s.patchRule(t, rulePage("simplicity-first"), PagePatch{Edits: edit}); err != nil {
		t.Fatal(err)
	}
	if got := s.only(t).Quotes; !slices.Equal(got, []string{proved}) {
		t.Fatalf("quotes = %q", got)
	}
	// A new sentence drops the old one's proof; the newest come first and at most three are kept.
	for _, proof := range []string{"one", "two", "three", "four"} {
		if _, err := s.patchRule(t, rulePage("simplicity-first"), PagePatch{Rule: &RuleWrite{Proof: proof}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.only(t).Quotes; !slices.Equal(got, []string{"four", "three", "two"}) {
		t.Fatalf("quotes = %q", got)
	}
	if _, err := s.patchRule(t, rulePage("simplicity-first"), PagePatch{Rule: &RuleWrite{Rule: "Delete first.", Proof: "five"}}); err != nil {
		t.Fatal(err)
	}
	if got := s.only(t).Quotes; !slices.Equal(got, []string{"five"}) {
		t.Fatalf("quotes = %q", got)
	}
}

func TestSayingARuleAgainKeepsTheOtherEditsOrRefusesThem(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	s.rule(t, "simplicity-first", "Delete before you add.", ScopeGlobal, "")
	s.rule(t, "sidebar", "The sidebar groups by folder.", "repo:persona", "none")
	result, err := s.patchRule(t, rulePage("simplicity-first"), PagePatch{Summary: "\u5148\u5220\u518d\u52a0 delete first",
		Rule: &RuleWrite{Proof: "again"}})
	if err != nil || result.Rule == nil || result.Rule.Action != "confirmed" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if page := s.text(t, rulePage("simplicity-first")); !strings.Contains(page, "delete first") {
		t.Fatalf("the summary was dropped:\n%s", page)
	}
	other := PagePatch{Summary: "\u4fa7\u680f sidebar", Rule: &RuleWrite{Replaces: "same:simplicity-first", Proof: "again"}}
	if _, err := s.patchRule(t, rulePage("sidebar"), other); err == nil || !strings.Contains(err.Error(), "without rule") {
		t.Fatalf("edits of another page went with same: %v", err)
	}
	// Said in other words, the page keeps its sentence, and the answer says so.
	other = PagePatch{Rule: &RuleWrite{Rule: "Simplify first.", Replaces: "same:simplicity-first", Proof: "simplify"}}
	result, err = s.patchRule(t, rulePage("sidebar"), other)
	if err != nil || result.Rule == nil || result.Rule.Action != "confirmed" || !strings.Contains(result.Hint, "Delete before you add.") {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if got := s.inForce(t); !slices.Equal(got, []string{"Delete before you add.", "The sidebar groups by folder."}) {
		t.Fatalf("in force = %q", got)
	}
}

func TestAnEndDateStaysUntilTheOwnerDropsIt(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	article := ruleArticle("freeze", "No releases this week.", ScopeGlobal, "")
	article.Rule.Until = "2026-01-31"
	if _, err := s.engine.Create(t.Context(), article, "test/main"); err != nil {
		t.Fatal(err)
	}
	result, err := s.patchRule(t, rulePage("freeze"), PagePatch{Rule: &RuleWrite{Rule: "No releases this week.", Proof: "again"}})
	if err != nil || s.only(t).Until != "2026-01-31" || !strings.Contains(result.Hint, "2026-01-31") {
		t.Fatalf("result = %+v, %v, until %q", result, err, s.only(t).Until)
	}
	// New words said to be the same rule are not written, and the answer says so.
	result, err = s.patchRule(t, rulePage("freeze"), PagePatch{Rule: &RuleWrite{Rule: "Freeze releases.", Replaces: "same:freeze", Proof: "freeze"}})
	if err != nil || !strings.Contains(result.Hint, "Kept this page's rule (No releases this week.)") || !strings.Contains(result.Hint, "2026-01-31") {
		t.Fatalf("result = %+v, %v", result, err)
	}
	result, err = s.patchRule(t, rulePage("freeze"), PagePatch{Rule: &RuleWrite{Until: "none", Proof: "for good"}})
	if err != nil || result.Rule == nil || result.Rule.Action != "changed" || s.only(t).Until != "" {
		t.Fatalf("result = %+v, %v, until %q", result, err, s.only(t).Until)
	}
}

func TestFormattingAnExpiredRuleKeepsItsEndDateAndProof(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	const original = "Freeze releases. Accept fixes for open incidents."
	const formatted = "Freeze releases.\n\nAccept fixes for open incidents."
	article := ruleArticle("freeze", original, ScopeGlobal, "")
	article.Rule.Until = "2026-01-01"
	if _, err := s.engine.Create(t.Context(), article, "test/main"); err != nil {
		t.Fatal(err)
	}
	before := s.only(t)
	result, err := s.patchRule(t, rulePage("freeze"), PagePatch{Rule: &RuleWrite{Rule: formatted, Proof: "Format as two paragraphs."}})
	if err != nil || result.Commit == "" {
		t.Fatalf("formatting rule: %+v, %v", result, err)
	}
	got := s.only(t)
	if got.Text != formatted || got.Until != before.Until || got.InForce(ruleDay) || !slices.Contains(got.Quotes, before.Quotes[0]) {
		t.Fatalf("formatted rule = %+v", got)
	}
}

// Retiring a repository's page, or dropping an alias of it, must not switch its rules off.
func TestARepositorysRulesOutliveItsPage(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, nil)
	s.rule(t, "sidebar", "The sidebar groups by folder.", "repo:persona", "")
	doc, err := s.engine.Document(t.Context(), personaRepo, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.Change(t.Context(), Change{Operation: "retire", Paths: []string{personaRepo}, Reason: "moved",
		Message: "knowledge: retire", expected: doc.Ref, source: "test/agent"}); err != nil {
		t.Fatal(err)
	}
	rules, repos, err := s.engine.Standing(t.Context())
	if err != nil || len(rules) != 1 || len(repos) != 1 || repos[0].ID != "repo:persona" ||
		!slices.Equal(repos[0].Names, []string{"persona", "desk", "example/desk"}) {
		t.Fatalf("repositories = %+v, %v", repos, err)
	}
}

// A repository page merged into another takes its rules along, and they are recognized by the new page's names.
func TestAMergedRepositoryKeepsItsRules(t *testing.T) {
	t.Parallel()
	s := rulesStore(t, map[string]string{"knowledge/entities/repos/desk.md": "---\nentity_type: repo\nentity_id: repo:desk\ntitle: Desk\n" +
		"domain: operations\naliases: [desk-app]\nsummary: \"Desk \u4ed3\u5e93 repository\"\nlast_confirmed: \"2026-01-01\"\nsource: [code]\n---\n" +
		"# Desk\n\n## Evidence\n2026-01-01 code Read it.\n"})
	s.rule(t, "sidebar", "The sidebar groups by folder.", "repo:persona", "")
	doc, err := s.engine.Document(t.Context(), personaRepo, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.Change(t.Context(), Change{Operation: "retire", Paths: []string{personaRepo}, Reason: "merged",
		SupersededBy: "repo:desk", Message: "knowledge: retire", expected: doc.Ref, source: "test/agent"}); err != nil {
		t.Fatal(err)
	}
	rules, repos, err := s.engine.Standing(t.Context())
	if err != nil || len(rules) != 1 || rules[0].Scope != "repo:desk" || len(repos) != 1 || !slices.Contains(repos[0].Names, "desk-app") {
		t.Fatalf("rules = %+v, repositories = %+v, %v", rules, repos, err)
	}
	// Changing it then moves it to the page it is in now.
	result, err := s.patchRule(t, rulePage("sidebar"), PagePatch{Rule: &RuleWrite{Rule: "Group the sidebar by folder.", Replaces: "none", Proof: "again"}})
	if err != nil || result.Rule == nil || result.Rule.Scope != "repo:desk" {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func equalFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
