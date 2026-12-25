package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCodeRepo simulates a checked-out code repository in memory for names.go without starting child processes.
type fakeCodeRepo struct {
	dir     string
	remote  string
	head    string
	commits map[string]map[string]string // rev -> path -> content
	dates   map[string]string            // YYYY-MM-DD -> rev
	delay   time.Duration                // optional delay to test timeout fallback
}

func makeFakeCodeCheckout(t *testing.T, root, name, remote string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = %s\n", remote)
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func installFakeCodeRepos(t *testing.T, s store, roots []string, repos ...*fakeCodeRepo) {
	t.Helper()
	cfg, err := json.Marshal(map[string]any{"roots": roots, "future_field": true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.state, checkoutsFileName), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	byDir := map[string]*fakeCodeRepo{}
	for _, r := range repos {
		byDir[filepath.Clean(r.dir)] = r
	}
	var mu sync.Mutex
	s.engine.run = func(ctx context.Context, wd string, args ...string) (string, error) {
		mu.Lock()
		cr := byDir[filepath.Clean(wd)]
		mu.Unlock()
		if cr == nil {
			return s.git.run(ctx, wd, args...)
		}
		if cr.delay > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(cr.delay):
			}
		}
		cmd := gitSubcommand(args)
		switch cmd {
		case "rev-parse":
			if cr.head == "" {
				return "", errors.New("git rev-parse failed (exit 128)")
			}
			return cr.head + "\n", nil
		case "ls-tree":
			rev := args[len(args)-1]
			var paths []string
			for p := range cr.commits[rev] {
				paths = append(paths, p)
			}
			slices.Sort(paths)
			return strings.Join(paths, "\n") + "\n", nil
		case "rev-list":
			for _, arg := range args {
				if day, ok := strings.CutPrefix(arg, "--before="); ok {
					day = day[:min(len(day), len(time.DateOnly))]
					if rev, ok := cr.dates[day]; ok {
						return rev + "\n", nil
					}
					return "", nil
				}
			}
			return "", nil
		case "grep":
			var terms []string
			rev := ""
			for i := 0; i < len(args); i++ {
				if args[i] == "-e" && i+1 < len(args) {
					terms = append(terms, args[i+1])
					i++
				} else if args[i] == "--" && i > 0 {
					rev = args[i-1]
				}
			}
			var hits []string
			for _, content := range cr.commits[rev] {
				for _, tok := range terms {
					if strings.Contains(content, tok) {
						hits = append(hits, tok)
					}
				}
			}
			if len(hits) == 0 {
				return "", errors.New("git grep failed (exit 1)")
			}
			return strings.Join(hits, "\n") + "\n", nil
		}
		return "", fmt.Errorf("unexpected fake code repo command %s", cmd)
	}
	s.engine.runInput = func(ctx context.Context, wd, stdin string, args ...string) (string, error) {
		mu.Lock()
		cr := byDir[filepath.Clean(wd)]
		mu.Unlock()
		if cr == nil {
			return "", errors.New("unknown checkout")
		}
		if cr.delay > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(cr.delay):
			}
		}
		batchCheck := slices.Contains(args, "--batch-check=%(objecttype)")
		var out strings.Builder
		for _, line := range strings.Split(strings.TrimSuffix(stdin, "\n"), "\n") {
			if line == "" {
				continue
			}
			rev, path, ok := strings.Cut(line, ":")
			if !ok {
				out.WriteString(line + " missing\n")
				continue
			}
			content, exists := cr.commits[rev][path]
			if !exists {
				out.WriteString(line + " missing\n")
				continue
			}
			if batchCheck {
				out.WriteString("blob\n")
				continue
			}
			fmt.Fprintf(&out, "deadbeef blob %d\n%s\n", len(content), content)
		}
		return out.String(), nil
	}
}

func TestCanonRemoteURLAndCheckoutDiscovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ raw, want string }{
		{"https://github.com/example-org/alpha.git", "github.com/example-org/alpha"},
		{"git@git.example.com:team/beta_repo.git", "git.example.com/team/beta_repo"},
		{"ssh://git@git.example.com:2222/team/gamma.git", "git.example.com/team/gamma"},
		{"/local/path/repo", ""},
		{"", ""},
	} {
		if got := canonRemoteURL(tc.raw); got != tc.want {
			t.Errorf("canonRemoteURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	root := t.TempDir()
	alphaDir := makeFakeCodeCheckout(t, root, "alpha", "https://git.example.com/org/alpha.git")
	_ = makeFakeCodeCheckout(t, root, "ambiguous", "https://git.example.com/org/shared.git")
	// Nested worktree dir must be skipped.
	_ = makeFakeCodeCheckout(t, filepath.Join(root, ".worktrees"), "alpha-wt", "https://git.example.com/org/alpha.git")

	raw := discoverCheckouts([]string{root})
	if len(raw) != 2 {
		t.Fatalf("discovered = %+v, want 2 checkouts (skipping .worktrees)", raw)
	}
	pages := []Page{
		{Path: "knowledge/entities/repos/alpha.md", Metadata: Metadata{EntityType: "repo", EntityID: "repo:alpha", Status: "current", Title: "Alpha"}},
		{Path: "knowledge/entities/repos/shared_a.md", Metadata: Metadata{EntityType: "repo", EntityID: "repo:shared_a", Status: "current", Aliases: []string{"shared"}}},
		{Path: "knowledge/entities/repos/shared_b.md", Metadata: Metadata{EntityType: "repo", EntityID: "repo:shared_b", Status: "current", Aliases: []string{"shared"}}},
	}
	matched := matchCheckouts(pages, raw)
	if len(matched) != 1 || matched["repo:alpha"].Dir != alphaDir {
		t.Fatalf("matched = %+v, want only repo:alpha -> %s", matched, alphaDir)
	}
}

func TestFreshnessTiersByFactType(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	mk := func(meta, body string) sourcePage {
		p, err := parsePage("knowledge/entities/runbooks/sample.md", "---\n"+meta+"\n---\n"+body)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 1. Owner rule & user_confirmed-only -> never time-based.
	rulePage := mk("entity_type: decision\nrule: Keep it simple.\napplies_to: global\nlast_confirmed: \"2025-01-01\"\nsource: [user_confirmed]", "# Rule\n\nBody.\n")
	if freshnessTier(rulePage.Page) != TierOwner || freshness(rulePage.Page, now) || liveNeedsVerify(rulePage.Metadata, now) {
		t.Fatalf("rule page tier/freshness wrong: tier=%s stale=%v", freshnessTier(rulePage.Page), freshness(rulePage.Page, now))
	}
	if check, debt := formatCheck(rulePage, NameCheck{}, now); !strings.Contains(check, "The owner's rule, in force since 2025-01-01. Only the owner changes it.") || debt {
		t.Fatalf("rule check = %q debt=%v", check, debt)
	}
	ownerOnly := mk("entity_type: qa\nlast_confirmed: \"2025-01-01\"\nsource: [user_confirmed]", "# Owner pref\n\nBody.\n")
	if freshnessTier(ownerOnly.Page) != TierOwner || freshness(ownerOnly.Page, now) {
		t.Fatalf("user_confirmed-only marked stale: tier=%s stale=%v", freshnessTier(ownerOnly.Page), freshness(ownerOnly.Page, now))
	}

	// 2. Incident -> never expires.
	inc := mk("entity_type: incident\nlast_confirmed: \"2024-01-01\"\nsource: [live_test, code]", "# Outage\n\nSaw `oldSymbol` in `server/internal/old.go`.\n")
	if freshnessTier(inc.Page) != TierIncident || freshness(inc.Page, now) || liveNeedsVerify(inc.Metadata, now) {
		t.Fatalf("incident expired: tier=%s stale=%v live=%v", freshnessTier(inc.Page), freshness(inc.Page, now), liveNeedsVerify(inc.Metadata, now))
	}

	// 3. Code-fact -> not date-stale; verified by identifier presence.
	code := mk("entity_type: runbook\nlast_confirmed: \"2025-01-01\"\nsource: [code]", "# Code\n\nSee `server/internal/app/run.go` and `handleStart`.\n")
	if freshnessTier(code.Page) != TierCode || freshness(code.Page, now) {
		t.Fatalf("code page marked date-stale: tier=%s stale=%v", freshnessTier(code.Page), freshness(code.Page, now))
	}

	// 4. Live_test / command -> never date-stale, live-verify warning iff > 7d.
	liveOld := mk("entity_type: runbook\nlast_confirmed: \"2026-11-30\"\nsource: [live_test]", "# Live\n\nEndpoint status.\n")
	if freshnessTier(liveOld.Page) != TierLive || freshness(liveOld.Page, now) || !liveNeedsVerify(liveOld.Metadata, now) {
		t.Fatalf("live old page wrong: tier=%s stale=%v live=%v", freshnessTier(liveOld.Page), freshness(liveOld.Page, now), liveNeedsVerify(liveOld.Metadata, now))
	}
	if check, debt := formatCheck(liveOld, NameCheck{}, now); check != "Values seen on 2026-11-30. Look them up live before you act." || debt {
		t.Fatalf("live old check = %q debt=%v", check, debt)
	}
	liveRecent := mk("entity_type: runbook\nlast_confirmed: \"2026-12-20\"\nsource: [command]", "# Live\n\nEndpoint status.\n")
	if liveNeedsVerify(liveRecent.Metadata, now) {
		t.Fatal("5-day-old command page should not warn")
	}

	// 5. Remaining docs/people -> date window applies.
	docOld := mk("entity_type: qa\nlast_confirmed: \"2026-01-01\"\nsource: [doc]", "# Policy\n\nGeneral overview.\n")
	if freshnessTier(docOld.Page) != TierDate || !freshness(docOld.Page, now) {
		t.Fatalf("old doc page should be date-stale: tier=%s stale=%v", freshnessTier(docOld.Page), freshness(docOld.Page, now))
	}
}

func TestCodeNameFreshnessTwelveStalePagesAndZeroFalseAlarms(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	files := map[string]string{
		"knowledge/entities/repos/alpha.md": "---\nentity_type: repo\nentity_id: repo:alpha\ntitle: Alpha\ndomain: operations\n" +
			"aliases: [alpha, example/alpha]\nsummary: \"Alpha \u4ed3\u5e93 repository\"\nlast_confirmed: \"2026-12-25\"\nsource: [code]\n---\n" +
			"# Alpha\n\n## Evidence\n- 2026-12-25 code Checked.\n",
	}
	baseFiles := map[string]string{}
	headFiles := map[string]string{}

	// 12 truly stale pages (6 linked via repo:alpha, 6 resolved via >=2 unique cited paths).
	stalePaths := make([]string, 0, 12)
	for i := 1; i <= 12; i++ {
		f1 := fmt.Sprintf("pkg/mod%02d/handler.go", i)
		f2 := fmt.Sprintf("pkg/mod%02d/types.go", i)
		keptSym := fmt.Sprintf("keepSymbol%02d", i)
		goneSym := fmt.Sprintf("removedSymbol%02d", i)
		baseFiles[f1] = fmt.Sprintf("package mod%02d\nfunc %s() {}\nfunc %s() {}\n", i, keptSym, goneSym)
		baseFiles[f2] = fmt.Sprintf("package mod%02d\ntype Config%02d struct{}\n", i, i)
		headFiles[f1] = fmt.Sprintf("package mod%02d\nfunc %s() {}\n", i, keptSym)
		headFiles[f2] = baseFiles[f2]

		rel := ""
		if i <= 6 {
			rel = "relations: [related_to|repo:alpha]\n"
		}
		pagePath := fmt.Sprintf("knowledge/entities/runbooks/stale_%02d.md", i)
		stalePaths = append(stalePaths, pagePath)
		files[pagePath] = fmt.Sprintf("---\nentity_type: runbook\nentity_id: runbook:stale_%02d\ntitle: Stale %02d\ndomain: operations\n%s"+
			"summary: \"\u8fc7\u65f6 stale %02d\"\nlast_confirmed: \"2026-11-20\"\nsource: [code]\n---\n"+
			"# Stale %02d\n\nUses `%s` and `%s` in `%s` and `%s`, plus non-code `%s`.\n\n## Evidence\n- 2026-11-20 code Verified.\n",
			i, i, rel, i, i, keptSym, goneSym, f1, f2, "neverInCodeToken")
	}

	// Healthy page 1: all symbols still in cited file, plus never-in-code backtick token.
	baseFiles["pkg/healthy/core.go"] = "package healthy\nfunc activeEngine() {}\nfunc stableWorker() {}\n"
	headFiles["pkg/healthy/core.go"] = baseFiles["pkg/healthy/core.go"]
	files["knowledge/entities/runbooks/healthy_inplace.md"] = "---\nentity_type: runbook\nentity_id: runbook:healthy_inplace\ntitle: Healthy Inplace\ndomain: operations\n" +
		"relations: [related_to|repo:alpha]\nsummary: \"\u5065\u5eb7 healthy inplace\"\nlast_confirmed: \"2026-11-20\"\nsource: [code]\n---\n" +
		"# Healthy Inplace\n\nCalls `activeEngine` and `stableWorker` in `pkg/healthy/core.go`, ignores `prosaicNonCodeTag`.\n\n## Evidence\n- 2026-11-20 code Verified.\n"

	// Healthy page 2: symbol moved from old.go to new.go (git grep -F finds it -> 0 alarm!).
	baseFiles["pkg/moved/old.go"] = "package moved\nfunc migratedHelper() {}\n"
	headFiles["pkg/moved/old.go"] = "package moved\n"
	headFiles["pkg/moved/new.go"] = "package moved\nfunc migratedHelper() {}\n"
	files["knowledge/entities/runbooks/healthy_moved.md"] = "---\nentity_type: runbook\nentity_id: runbook:healthy_moved\ntitle: Healthy Moved\ndomain: operations\n" +
		"relations: [related_to|repo:alpha]\nsummary: \"\u642c\u5bb6 healthy moved\"\nlast_confirmed: \"2026-11-20\"\nsource: [code]\n---\n" +
		"# Healthy Moved\n\nCalls `migratedHelper` in `pkg/moved/old.go`.\n\n## Evidence\n- 2026-11-20 code Verified.\n"

	// Incident page citing a deleted symbol -> must NEVER be flagged.
	files["knowledge/entities/incidents/past_bug.md"] = "---\nentity_type: incident\nentity_id: incident:past_bug\ntitle: Past Bug\ndomain: operations\n" +
		"relations: [related_to|repo:alpha]\nsummary: \"\u4e8b\u6545 past bug\"\nlast_confirmed: \"2026-11-20\"\nsource: [code]\n---\n" +
		"# Past Bug\n\nCrashed in `removedSymbol01` inside `pkg/mod01/handler.go`.\n\n## Evidence\n- 2026-11-20 code Postmortem.\n"

	s := newStore(t, "local", files)
	s.engine.now = func() time.Time { return now }
	if _, err := s.engine.UpdateRegistry(t.Context(), RegistryChange{Kind: "rebuild", TransactionOptions: TransactionOptions{Message: "knowledge: rebuild registry"}}); err != nil {
		t.Fatalf("rebuild registry: %v", err)
	}

	// 1. Without checkouts.json (missing-checkout machine): 0 alarms, 0 errors, no slowdown.
	repMissing, err := s.engine.Doctor(t.Context(), nil)
	if err != nil {
		t.Fatalf("doctor without checkouts: %v", err)
	}
	if repMissing.Summary["missing_names"] != 0 || len(repMissing.Errors) != 0 {
		t.Fatalf("missing-checkout doctor had alarms: %+v", repMissing)
	}
	docNoCheckout, err := s.engine.Document(t.Context(), stalePaths[0], "")
	if err != nil || docNoCheckout.Check != "" || docNoCheckout.NeedsUpdate {
		t.Fatalf("missing-checkout read = %+v, err=%v", docNoCheckout, err)
	}

	// 2. With checkouts.json pointing at fake alpha repo.
	projectsRoot := t.TempDir()
	alphaDir := makeFakeCodeCheckout(t, projectsRoot, "alpha", "https://git.example.com/example/alpha.git")
	repoObj := &fakeCodeRepo{
		dir:    alphaDir,
		remote: "https://git.example.com/example/alpha.git",
		head:   "c94a524deadbeef",
		commits: map[string]map[string]string{
			"1111111base":     baseFiles,
			"c94a524deadbeef": headFiles,
		},
		dates: map[string]string{"2026-11-20": "1111111base", "2026-12-25": "c94a524deadbeef"},
	}
	installFakeCodeRepos(t, s, []string{projectsRoot}, repoObj)

	rep, err := s.engine.Doctor(t.Context(), nil)
	if err != nil {
		t.Fatalf("doctor with checkouts: %v", err)
	}
	var flagged []string
	for _, w := range rep.Warnings {
		if w.Code == "missing_names" {
			flagged = append(flagged, w.Path)
			if !strings.Contains(w.Detail, "alpha: removedSymbol") {
				t.Errorf("unexpected missing_names detail on %s: %q", w.Path, w.Detail)
			}
		}
	}
	slices.Sort(flagged)
	slices.Sort(stalePaths)
	if !slices.Equal(flagged, stalePaths) || rep.Summary["missing_names"] != 12 {
		t.Fatalf("flagged = %v (count=%d), want all 12 stale pages %v", flagged, rep.Summary["missing_names"], stalePaths)
	}

	// Reading each stale page shows missing name warning and never claims "verified".
	for _, p := range stalePaths {
		doc, err := s.engine.Document(t.Context(), p, "")
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if !strings.Contains(doc.Check, "No longer in alpha, though it was on 2026-11-20:") || strings.Contains(strings.ToLower(doc.Check), "verified") || !doc.NeedsUpdate {
			t.Fatalf("stale %s check = %q, needsUpdate=%v", p, doc.Check, doc.NeedsUpdate)
		}
	}

	// Healthy in-place page: reports names still present (never "verified"), no alarm, NeedsUpdate=false.
	docHealthy, err := s.engine.Document(t.Context(), "knowledge/entities/runbooks/healthy_inplace.md", "")
	if err != nil || docHealthy.Check != "All 2 names on this page are still in alpha@c94a524." || docHealthy.NeedsUpdate {
		t.Fatalf("healthy inplace check = %q, needsUpdate=%v, err=%v", docHealthy.Check, docHealthy.NeedsUpdate, err)
	}

	// Healthy moved page: git grep -F finds moved helper -> 0 alarm.
	docMoved, err := s.engine.Document(t.Context(), "knowledge/entities/runbooks/healthy_moved.md", "")
	if err != nil || docMoved.Check != "1 name on this page is still in alpha@c94a524." || docMoved.NeedsUpdate {
		t.Fatalf("healthy moved check = %q, needsUpdate=%v, err=%v", docMoved.Check, docMoved.NeedsUpdate, err)
	}

	// Incident page: never alarmed.
	docInc, err := s.engine.Document(t.Context(), "knowledge/entities/incidents/past_bug.md", "")
	if err != nil || docInc.Check != "" || docInc.NeedsUpdate {
		t.Fatalf("incident check = %q, needsUpdate=%v, err=%v", docInc.Check, docInc.NeedsUpdate, err)
	}

	// 3. Incomplete history (rev-list returns empty) -> graceful fallback, 0 false alarms.
	repoObj.dates = map[string]string{}
	docShallow, err := s.engine.Document(t.Context(), stalePaths[0], "")
	if err != nil || docShallow.Check != "" || docShallow.NeedsUpdate {
		t.Fatalf("shallow history check = %q, needsUpdate=%v, err=%v", docShallow.Check, docShallow.NeedsUpdate, err)
	}

	// 4. Timeout fallback -> returns document cleanly without error or alarm.
	repoObj.dates = map[string]string{"2026-11-20": "1111111base"}
	repoObj.delay = 80 * time.Millisecond
	s.engine.nameTimeout = 15 * time.Millisecond
	docSlow, err := s.engine.Document(t.Context(), stalePaths[0], "")
	if err != nil || docSlow.Check != "" || docSlow.NeedsUpdate {
		t.Fatalf("timeout read = %q, needsUpdate=%v, err=%v", docSlow.Check, docSlow.NeedsUpdate, err)
	}
}
