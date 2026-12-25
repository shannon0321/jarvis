package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type stubMemory struct {
	reads []ReadRecord
	told  map[string][]byte
}

func (m *stubMemory) PutKnowledgeRead(_ context.Context, machine, session, page string, at time.Time) error {
	for i := range m.reads {
		if m.reads[i].MachineID == machine && m.reads[i].SessionID == session && m.reads[i].Page == page {
			m.reads[i].ReadAt = at
			return nil
		}
	}
	m.reads = append(m.reads, ReadRecord{MachineID: machine, SessionID: session, Page: page, ReadAt: at})
	return nil
}

func (m *stubMemory) KnowledgeReadsWithToldSince(_ context.Context, since time.Time) ([]ReadRecord, error) {
	var out []ReadRecord
	for _, r := range m.reads {
		if r.ReadAt.Before(since) {
			continue
		}
		cp := r
		if m.told != nil {
			cp.Told = m.told[r.MachineID+"/"+r.SessionID]
		}
		out = append(out, cp)
	}
	return out, nil
}

func (m *stubMemory) KnowledgeReadsBySession(_ context.Context, machine, session string) ([]string, error) {
	var rows []ReadRecord
	for _, r := range m.reads {
		if r.MachineID == machine && r.SessionID == session {
			rows = append(rows, r)
		}
	}
	slices.SortFunc(rows, func(a, b ReadRecord) int {
		if d := b.ReadAt.Compare(a.ReadAt); d != 0 {
			return d
		}
		return strings.Compare(a.Page, b.Page)
	})
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Page
	}
	return out, nil
}

func (m *stubMemory) KnowledgeTold(_ context.Context, session string) ([]byte, error) {
	if m.told == nil {
		return nil, nil
	}
	return m.told[session], nil
}

func (m *stubMemory) PutKnowledgeTold(_ context.Context, session string, told []byte, _ time.Time) error {
	if m.told == nil {
		m.told = map[string][]byte{}
	}
	m.told[session] = append([]byte(nil), told...)
	return nil
}

func (m *stubMemory) PutOwnerWords(context.Context, string, time.Time) error { return nil }
func (m *stubMemory) OwnerWordsSince(context.Context, time.Time) ([]string, error) {
	return nil, nil
}

func gitRun(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

func TestL1CatalogSixReadersTwoTitleSplitReposBudgetAndStaleHint(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	stateDir := t.TempDir()
	kbRepo := filepath.Join(stateDir, "kb")
	if err := os.MkdirAll(kbRepo, 0o700); err != nil {
		t.Fatal(err)
	}
	gitEnv := []string{
		"GIT_AUTHOR_NAME=tester", "GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=tester", "GIT_COMMITTER_EMAIL=tester@example.com",
	}
	gitRun(t, kbRepo, gitEnv, "init", "--initial-branch", "knowledge")

	// Set up a real local code checkout with one removed symbol so MissingNames triggers end-to-end.
	codeRoot := t.TempDir()
	alphaCheckout := filepath.Join(codeRoot, "alpha")
	if err := os.MkdirAll(filepath.Join(alphaCheckout, "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitRun(t, alphaCheckout, gitEnv, "init", "--initial-branch", "main")
	gitRun(t, alphaCheckout, gitEnv, "remote", "add", "origin", "https://example.com/org/alpha.git")
	if err := os.WriteFile(filepath.Join(alphaCheckout, "pkg/worker.go"), []byte("package pkg\nfunc legacyDrainHook() {}\nfunc oldRetryLatch() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, alphaCheckout, gitEnv, "add", ".")
	gitRun(t, alphaCheckout, append(gitEnv, "GIT_AUTHOR_DATE=2026-12-01T10:00:00Z", "GIT_COMMITTER_DATE=2026-12-01T10:00:00Z"), "commit", "-m", "initial")
	if err := os.WriteFile(filepath.Join(alphaCheckout, "pkg/worker.go"), []byte("package pkg\nfunc currentWorkerLoop() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, alphaCheckout, gitEnv, "add", ".")
	gitRun(t, alphaCheckout, append(gitEnv, "GIT_AUTHOR_DATE=2026-12-20T10:00:00Z", "GIT_COMMITTER_DATE=2026-12-20T10:00:00Z"), "commit", "-m", "remove old symbols")
	gitRun(t, alphaCheckout, gitEnv, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitRun(t, alphaCheckout, gitEnv, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	// Write checkouts.json beside store.json.
	checkoutsRaw, _ := json.Marshal(map[string]any{"roots": []string{codeRoot}})
	if err := os.WriteFile(filepath.Join(stateDir, "checkouts.json"), checkoutsRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	writePage := func(rel, content string) {
		t.Helper()
		full := filepath.Join(kbRepo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writePage("knowledge/entities/repos/alpha.md", "---\nentity_type: repo\nentity_id: repo:alpha\ntitle: Alpha\ndomain: tooling\naliases: [alpha]\nsummary: \"仓库 alpha repo\"\nlast_confirmed: \"2026-12-01\"\nsource: [code]\n---\n# Alpha\n\n## Evidence\n- 2026-12-01 code Checked.\n")
	writePage("knowledge/entities/repos/beta.md", "---\nentity_type: repo\nentity_id: repo:beta\ntitle: Beta\ndomain: tooling\naliases: [beta]\nsummary: \"仓库 beta repo\"\nlast_confirmed: \"2026-12-01\"\nsource: [code]\n---\n# Beta\n\n## Evidence\n- 2026-12-01 code Checked.\n")

	// 4 alpha pages (a1 references two removed symbols in pkg/worker.go) + 4 beta pages + 2 title-search pages.
	writePage("knowledge/entities/runbooks/a1.md", "---\nentity_type: runbook\nentity_id: runbook:a1\ntitle: Alpha drain guide\ndomain: tooling\nrelations: [\"applies_to|repo:alpha\"]\nsummary: \"手册 Alpha drain\"\nlast_confirmed: \"2026-12-01\"\nsource: [code]\n---\n# Alpha drain guide\n\nSee pkg/worker.go for `legacyDrainHook` and `oldRetryLatch`.\n\n## Evidence\n- 2026-12-01 code Read pkg/worker.go.\n")
	for _, slug := range []string{"a2", "a3", "a4", "b1", "b2", "b3", "b4"} {
		writePage("knowledge/entities/runbooks/"+slug+".md", fmt.Sprintf("---\nentity_type: runbook\nentity_id: runbook:%s\ntitle: Guide %s\ndomain: tooling\nsummary: \"指南 Guide %s\"\nlast_confirmed: \"2026-12-20\"\nsource: [doc]\n---\n# Guide %s\n\nBody.\n\n## Evidence\n- 2026-12-20 doc Read.\n", slug, slug, slug, slug))
	}
	writePage("knowledge/entities/runbooks/t1.md", "---\nentity_type: runbook\nentity_id: runbook:t1\ntitle: Zephyr turbine calibration\ndomain: tooling\nsummary: \"涡轮校准 Zephyr turbine calibration\"\nlast_confirmed: \"2026-12-20\"\nsource: [doc]\n---\n# Zephyr turbine calibration\n\nAdjust the zephyr turbine nozzle.\n\n## Evidence\n- 2026-12-20 doc Read.\n")
	writePage("knowledge/entities/runbooks/t2.md", "---\nentity_type: runbook\nentity_id: runbook:t2\ntitle: Zephyr turbine safety limits\ndomain: tooling\nsummary: \"安全上限 Zephyr turbine safety\"\nlast_confirmed: \"2026-12-20\"\nsource: [doc]\n---\n# Zephyr turbine safety limits\n\nZephyr turbine max pressure.\n\n## Evidence\n- 2026-12-20 doc Read.\n")
	gitRun(t, kbRepo, gitEnv, "add", ".")
	gitRun(t, kbRepo, gitEnv, "commit", "-m", "seed pages")

	store := engine.New(engine.Options{StateDir: stateDir, Now: func() time.Time { return now }})
	if err := store.Configure(ctx, engine.Store{Mode: "local", Path: kbRepo, Branch: "knowledge"}); err != nil {
		t.Fatal(err)
	}

	mem := &stubMemory{told: map[string][]byte{}}
	recordSession := func(sid string, repos []string, at time.Time, pages ...string) {
		raw, _ := json.Marshal(heard{Repos: repos})
		mem.told["box/"+sid] = raw
		for _, p := range pages {
			_ = mem.PutKnowledgeRead(ctx, "box", sid, "knowledge/entities/runbooks/"+p+".md", at)
		}
	}
	// Alpha has heavy traffic (a1: 4 votes, a2: 3, a3: 2, a4: 1); Beta has light traffic (b1: 2, b2: 1, b3: 1, b4: 1).
	// An expired read (>30d) for b4 must not count.
	recordSession("s-old", []string{"repo:beta"}, now.Add(-31*24*time.Hour), "b4")
	recordSession("sa1", []string{"repo:alpha"}, now.Add(-2*time.Hour), "a1", "a2", "a3", "a4")
	recordSession("sa2", []string{"repo:alpha"}, now.Add(-3*time.Hour), "a1", "a2", "a3")
	recordSession("sa3", []string{"repo:alpha"}, now.Add(-4*time.Hour), "a1", "a2")
	recordSession("sa4", []string{"repo:alpha"}, now.Add(-5*time.Hour), "a1")
	recordSession("sb1", []string{"repo:beta"}, now.Add(-2*time.Hour), "b1", "b2", "b3")
	recordSession("sb2", []string{"repo:beta"}, now.Add(-3*time.Hour), "b1")

	d := New(Dependencies{Store: store, Memory: mem, Now: func() time.Time { return now }})
	h := d.Handout(ctx, Place{Named: []string{"alpha", "beta"}, Title: "Zephyr turbine calibration"})
	ids := h.CatalogIDs()
	if len(ids) != 8 {
		t.Fatalf("catalog len = %d (%v), want 8", len(ids), ids)
	}
	// First 6 split evenly across alpha (a1, a2, a3) and beta (b1, b2, b3); last 2 from title search (t1, t2).
	wantFirstSix := []string{"runbook:a1", "runbook:b1", "runbook:a2", "runbook:b2", "runbook:a3", "runbook:b3"}
	if !slices.Equal(ids[:6], wantFirstSix) {
		t.Fatalf("reader split = %v, want %v", ids[:6], wantFirstSix)
	}
	if !slices.Contains(ids[6:], "runbook:t1") || !slices.Contains(ids[6:], "runbook:t2") {
		t.Fatalf("title search slots = %v, want t1 and t2", ids[6:])
	}
	// a1 must carry missing-name staleness count (2 names gone) in the rendered catalog within <=800 bytes.
	rendered := prompts.RenderCatalog(h.Catalog)
	if len(rendered) > catalogMaxBytes {
		t.Fatalf("rendered catalog = %d bytes > %d:\n%s", len(rendered), catalogMaxBytes, rendered)
	}
	if !strings.Contains(rendered, "- runbook:a1 Alpha drain guide · 2 names gone") {
		t.Fatalf("missing stale hint on a1:\n%s", rendered)
	}

	// Main top-5 pages excludes non-Main sessions and caps at 5.
	for i, slug := range []string{"a1", "a2", "a3", "b1", "b2", "b3"} {
		_ = mem.PutKnowledgeRead(ctx, "server", "main-1", "knowledge/entities/runbooks/"+slug+".md", now.Add(-time.Duration(i+1)*time.Minute))
	}
	_ = mem.PutKnowledgeRead(ctx, "server", "main-old", "knowledge/entities/runbooks/b3.md", now.Add(-5*time.Hour))
	mainTop := d.TopMainPages(ctx, []string{"main-1", "main-old"}, MainRolloverPages)
	if len(mainTop) != 5 {
		t.Fatalf("mainTop len = %d (%+v), want 5", len(mainTop), mainTop)
	}
	// b3 was opened across 2 Main segments so it ranks first.
	if mainTop[0].ID != "runbook:b3" {
		t.Fatalf("mainTop[0] = %+v, want runbook:b3", mainTop[0])
	}
}

func TestFitCatalogEnforces800ByteBudgetWithLongTitles(t *testing.T) {
	t.Parallel()
	var candidates []prompts.CatalogPage
	for i := range 10 {
		candidates = append(candidates, prompts.CatalogPage{
			ID:           fmt.Sprintf("runbook:very_long_entity_identifier_%d", i),
			Title:        strings.Repeat("Long bilingual title 标题 ", 8),
			MissingNames: 2,
		})
	}
	got := fitCatalog(candidates, catalogMaxEntries, catalogMaxBytes, prompts.RenderCatalog)
	rendered := prompts.RenderCatalog(got)
	if len(got) == 0 || len(got) > catalogMaxEntries {
		t.Fatalf("fitCatalog count = %d", len(got))
	}
	if len(rendered) > catalogMaxBytes {
		t.Fatalf("rendered catalog = %d bytes > %d:\n%s", len(rendered), catalogMaxBytes, rendered)
	}
}
