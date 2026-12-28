package knowledgemcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/knowledge"
)

func testServer(t *testing.T) (*Server, *[]string) {
	t.Helper()
	return serverWithClock(t, func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) })
}

func serverWithClock(t *testing.T, now func() time.Time) (*Server, *[]string) {
	t.Helper()
	return serverWithGit(t, now, func(context.Context, string) error { return nil })
}

// serverWithGit runs before ahead of each git command's effect; an error fails the command.
func serverWithGit(t *testing.T, now func() time.Time, before func(context.Context, string) error) (*Server, *[]string) {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0700); err != nil {
		t.Fatal(err)
	}
	var commits []string
	git := func(ctx context.Context, wd string, args ...string) (string, error) {
		if err := before(ctx, args[0]); err != nil {
			return "", err
		}
		switch args[0] {
		case "rev-parse":
			switch args[1] {
			case "--show-toplevel":
				return wd, nil
			case "--absolute-git-dir":
				return gitDir, nil
			}
			return "synthetic-revision", nil
		case "symbolic-ref":
			return "knowledge", nil
		case "commit":
			commits = append(commits, args[3])
		case "status", "add":
		default:
			return "", errors.New("unexpected git command")
		}
		return "", nil
	}

	eng := knowledge.New(knowledge.Options{StateDir: dir, Git: git, Now: now})
	if err := eng.Configure(t.Context(), knowledge.Store{Mode: "local", Path: repo}); err != nil {
		t.Fatal(err)
	}
	return New(eng, "http", "fixture"), &commits
}

func article() knowledge.Article {
	return knowledge.Article{Domain: "equipment", Kind: "runbook",
		Markdown:  "# Balloon recovery\n\n\u6c14\u7403\u6062\u590d Balloon recovery\n\n## Valve\nInspect the old valve.\n\n## Evidence\n2026-01-01 test Checked the pressure.",
		Questions: []string{"\u6c14\u7403\u6062\u590d", "Balloon recovery"}}
}

func payload(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func TestKnowledgeWriteGateAndRevisionRace(t *testing.T) {
	t.Parallel()
	s, log := testServer(t)
	ctx := t.Context()
	a := article()
	a.Preview = true
	result, err := s.Call(ctx, "knowledge_create", payload(a))
	if err != nil || result.(knowledge.ChangeResult).Status != "dry_run" || len(*log) != 0 {
		t.Fatalf("preview: %v %v", result, err)
	}
	a.Preview = false
	result, err = s.Call(ctx, "knowledge_create", payload(a))
	if err != nil {
		t.Fatal(err)
	}
	created := result.(knowledge.ChangeResult)
	if created.Ref == "" || len(created.Recall) != 2 || len(*log) != 1 || !strings.Contains((*log)[0], "\n\nKnowledge-Source: http/") {
		t.Fatalf("creation: %+v, commits: %v", created, *log)
	}
	if _, err = s.Call(ctx, "knowledge_create", payload(a)); !errors.Is(err, knowledge.ErrAlreadyExists) {
		t.Fatalf("duplicate: %v", err)
	}
	found, err := s.Call(ctx, "knowledge_search", payload(map[string]any{"query": "Balloon recovery"}))
	if err != nil {
		t.Fatal(err)
	}
	top := found.(knowledge.Results).TopHit
	if top == nil {
		t.Fatal("no match")
	}
	doc, err := s.Call(ctx, "knowledge_read", payload(map[string]any{"ref": top.Path, "section": "Valve"}))
	if err != nil || doc.(knowledge.Document).Ref != created.Ref {
		t.Fatalf("read: %v %v", doc, err)
	}
	patch := func(text string) json.RawMessage {
		return payload(map[string]any{"ref": created.Ref, "edits": []map[string]string{{"old": "old valve", "new": text}}})
	}
	done := make(chan error, 2)
	for _, v := range []string{"blue valve", "green valve"} {
		go func() { _, err := s.Call(ctx, "knowledge_patch", patch(v)); done <- err }()
	}
	first, second := <-done, <-done
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, knowledge.ErrRevision) || len(*log) != 2 {
		t.Fatalf("writers: %v / %v commits=%d", first, second, len(*log))
	}
	if _, err = s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": created.Ref})); !errors.Is(err, knowledge.ErrRevision) {
		t.Fatalf("old ref: %v", err)
	}
	page, err := s.Call(ctx, "knowledge_scan", payload(map[string]string{"match": "valve", "kind": "runbook"}))
	if err != nil || len(page.(map[string]any)["matches"].([]knowledge.Match)) == 0 {
		t.Fatalf("scan: %v %v", page, err)
	}
}

func TestKnowledgeRejectsInvalidWrites(t *testing.T) {
	t.Parallel()
	s, log := testServer(t)
	a := article()
	for _, bad := range []knowledge.Article{
		{Domain: a.Domain, Markdown: a.Markdown, Questions: a.Questions[:1]},
		{Domain: a.Domain, Markdown: a.Markdown, Questions: []string{"\u6c14\u7403\u6062\u590d", "unfindableterm"}},
		{Domain: a.Domain, Markdown: strings.Replace(a.Markdown, "2026-01-01", "2099-01-01", 1), Questions: a.Questions},
		{Domain: a.Domain, Markdown: strings.Replace(a.Markdown, "## Evidence", "## Notes", 1), Questions: a.Questions},
	} {
		if _, err := s.Call(t.Context(), "knowledge_create", payload(bad)); err == nil {
			t.Fatal("accepted invalid article")
		}
	}
	for _, bad := range []string{`{"ref":"knowledge/a.md","edits":[{"old":"a","new":"b"}]}`, `{"ref":"a","edits":[{"section":"a","append":"b","text":"c"}]}`, `{"ref":"a","force":true}`} {
		if _, err := s.Call(t.Context(), "knowledge_patch", json.RawMessage(bad)); err == nil {
			t.Fatal("accepted invalid patch")
		}
	}
	if len(*log) != 0 {
		t.Fatal("invalid input committed")
	}
}

func TestKnowledgeCreateEvidenceFormats(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, evidence, problem string }{
		{name: "plain", evidence: "## Evidence\n2026-01-01 doc Checked the pressure."},
		{name: "comma and colon", evidence: "## Evidence\n- 2026-01-01, user_confirmed: Checked the pressure."},
		{name: "pipes and code spans", evidence: "## Evidence\n- `2026-01-01` | `user_confirmed` | Checked the pressure."},
		{name: "bold date and kind", evidence: "## Evidence\n- **2026-01-01** **code** Checked the pressure."},
		{name: "Chinese heading and later entry", evidence: "## \u8bc1\u636e\n- Still checking.\n- 2026-01-01 | live_test | Checked the pressure."},
		{name: "missing section", evidence: "## Notes\n2026-01-01 test Checked the pressure.", problem: "Include a ## Evidence section"},
		{name: "missing date", evidence: "## Evidence\n- test: Checked the pressure.", problem: "valid YYYY-MM-DD date"},
		{name: "invalid date", evidence: "## Evidence\n- 2026-02-30 test Checked the pressure.", problem: "valid YYYY-MM-DD date"},
		{name: "future date", evidence: "## Evidence\n- 2026-01-03 test Checked the pressure.", problem: "not in the future"},
		{name: "unknown source kind", evidence: "## Evidence\n- 2026-01-01 user_confirmed_: Checked the pressure.", problem: "verified source kind"},
		{name: "unverified source kind", evidence: "## Evidence\n- 2026-01-01 migrated: Checked the pressure.", problem: "verified source kind"},
		{name: "missing facts", evidence: "## Evidence\n- **2026-01-01** user_confirmed | ** |", problem: "supporting facts"},
		{name: "split evidence", evidence: "## Evidence\n- 2026-01-01\n- command: Checked the pressure.", problem: "verified source kind"},
		{name: "evidence outside section", evidence: "## Evidence\n\n## Notes\n2026-01-01 test Checked the pressure.", problem: "valid YYYY-MM-DD date"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, commits := testServer(t)
			a := article()
			body, _, _ := strings.Cut(a.Markdown, "## Evidence")
			a.Markdown = body + tc.evidence
			text, failed := s.Text(t.Context(), "knowledge_create", payload(a))
			if tc.problem == "" {
				if failed || len(*commits) != 1 {
					t.Fatalf("create failed: %s", text)
				}
				return
			}
			if !failed || len(*commits) != 0 || !strings.Contains(text, tc.problem) || !strings.Contains(text, "\nExample: - 2026-01-01 test Checked the pressure.") {
				t.Fatalf("expected %q and an example, got %q", tc.problem, text)
			}
		})
	}
}

func TestKnowledgePageByteBudget(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, commits := testServer(t)
	a := article()
	result, err := s.Call(ctx, "knowledge_create", payload(a))
	if err != nil {
		t.Fatal(err)
	}
	created := result.(knowledge.ChangeResult)
	name, _, _ := strings.Cut(created.Ref, "@")
	raw, err := s.engine.Read(ctx, name, "", true, false)
	if err != nil {
		t.Fatal(err)
	}
	const limit = 60000
	read, err := s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": created.Ref, "section": "Valve"}))
	if err != nil {
		t.Fatal(err)
	}
	outline := read.(knowledge.Document).Outline
	if want := fmt.Sprintf("total_bytes=%d\nmax_bytes=%d\n", len(raw), limit); !strings.HasPrefix(outline, want) {
		t.Fatalf("outline = %q, want prefix %q", outline, want)
	}

	const old = "old valve"
	large := strings.Repeat("\u6c14", 21000)
	size := len(raw) - len(old) + len(large)
	want := fmt.Sprintf("the page would have %d bytes, %d over its limit", size, size-limit)
	patch := payload(map[string]any{"ref": created.Ref, "edits": []map[string]string{{"old": old, "new": large}}})
	if text, failed := s.Text(ctx, "knowledge_patch", patch); !failed || !strings.HasPrefix(text, want) || !strings.Contains(text, `the largest sections: "Valve" (`) || len(*commits) != 1 {
		t.Fatalf("patch returned %q, want %q; commits = %d", text, want, len(*commits))
	}
	createServer, createCommits := testServer(t)
	a.Markdown = strings.Replace(a.Markdown, old, large, 1)
	if text, failed := createServer.Text(ctx, "knowledge_create", payload(a)); !failed || !strings.HasPrefix(text, want) || len(*createCommits) != 0 {
		t.Fatalf("create returned %q, want %q; commits = %d", text, want, len(*createCommits))
	}
}

func TestKnowledgeStdioHandshakeAndNotifications(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":"two","method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"knowledge_scan","arguments":{"match":"*"}}}
`
	var b bytes.Buffer
	if err := s.ServeStdio(t.Context(), strings.NewReader(input), &b); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "2025-06-18") || strings.Count(lines[1], `"name":"knowledge_`) != 5 || !strings.Contains(lines[2], `"isError":false`) {
		t.Fatal("invalid stdio replies")
	}
}

func TestKnowledgeHTTPWorkflow(t *testing.T) {
	t.Parallel()
	s, log := testServer(t)
	call := func(name string, args, out any) {
		t.Helper()
		body := payload(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		req := httptest.NewRequest("POST", "/api/v1/assistant/mcp/knowledge", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("MCP-Protocol-Version", "2025-11-25")
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		var got struct {
			ID     int
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.ID != 7 || got.Result.IsError || len(got.Result.Content) != 1 || json.Unmarshal([]byte(got.Result.Content[0].Text), out) != nil {
			t.Fatalf("failed %s: %s", name, rec.Body.String())
		}
	}
	var change knowledge.ChangeResult
	call("knowledge_create", article(), &change)
	var found knowledge.Results
	call("knowledge_search", map[string]any{"query": "Balloon"}, &found)
	if found.TopHit == nil {
		t.Fatal("missing created article")
	}
	var doc knowledge.Document
	call("knowledge_read", map[string]any{"ref": found.TopHit.Path}, &doc)
	if doc.Ref != change.Ref {
		t.Fatal("unexpected revision")
	}
	call("knowledge_patch", map[string]any{"ref": doc.Ref, "edits": []map[string]string{{"append": "Service", "text": "A synthetic marker."}}}, &change)
	var scan struct{ Matches []knowledge.Match }
	call("knowledge_scan", map[string]any{"match": "synthetic marker"}, &scan)
	if len(scan.Matches) != 1 || change.Ref == doc.Ref || len(*log) != 2 {
		t.Fatal("patch not visible")
	}
}

func TestKnowledgePageCursorAndQualityChecks(t *testing.T) {
	t.Parallel()
	s, log := testServer(t)
	a := article()
	a.Markdown = strings.Replace(a.Markdown, "old valve", strings.Repeat("balloon ", 560), 1)
	result, err := s.Call(t.Context(), "knowledge_create", payload(a))
	if err != nil {
		t.Fatal(err)
	}
	ref := result.(knowledge.ChangeResult).Ref
	first, err := s.Call(t.Context(), "knowledge_read", payload(map[string]string{"ref": ref}))
	if err != nil {
		t.Fatal(err)
	}
	page := first.(knowledge.Document)
	if page.Cursor == "" || page.Outline == "" {
		t.Fatal("missing long page navigation")
	}
	last, err := s.Call(t.Context(), "knowledge_read", payload(map[string]string{"ref": ref, "cursor": page.Cursor}))
	if err != nil || page.Text+last.(knowledge.Document).Text != a.Markdown+"\n" || last.(knowledge.Document).Outline != "" {
		t.Fatal("continuation lost text")
	}
	if _, err = s.Call(t.Context(), "knowledge_read", payload(map[string]string{"ref": ref, "section": "Valve", "cursor": page.Cursor})); err == nil {
		t.Fatal("section accepted another cursor")
	}
	if _, err = s.Call(t.Context(), "knowledge_patch", payload(map[string]any{"ref": ref, "edits": []map[string]string{{"old": "## Evidence", "new": "## Notes"}}})); err == nil || len(*log) != 1 {
		t.Fatal("affected check failed to protect evidence")
	}
}

func TestKnowledgePatchPreservesStaleDateAndChecksEvidence(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	s, log := serverWithClock(t, func() time.Time { return now })
	ctx := t.Context()
	result, err := s.Call(ctx, "knowledge_create", payload(article()))
	if err != nil {
		t.Fatal(err)
	}
	ref := result.(knowledge.ChangeResult).Ref
	now = now.AddDate(1, 0, 0)
	checkStale := func() {
		t.Helper()
		v, err := s.Call(ctx, "knowledge_search", payload(map[string]string{"query": "Balloon recovery"}))
		if err != nil {
			t.Fatal(err)
		}
		hit := v.(knowledge.Results).TopHit
		if hit == nil || !hit.Stale || hit.LastConfirmed != "2026-01-01" {
			t.Fatalf("unexpected freshness: %+v", hit)
		}
	}
	checkStale()
	patch := func(old, replacement string) (any, error) {
		return s.Call(ctx, "knowledge_patch", payload(map[string]any{"ref": ref, "edits": []map[string]string{{"old": old, "new": replacement}}}))
	}
	if _, err = patch("## Evidence", "## Notes"); err == nil || !strings.Contains(err.Error(), "missing_evidence: keep an Evidence section") {
		t.Fatalf("missing evidence accepted: %v", err)
	}
	v, err := patch("old valve", "blue valve")
	if err != nil {
		t.Fatal(err)
	}
	change := v.(knowledge.ChangeResult)
	if change.Ref == ref || change.Lost != nil || len(*log) != 2 {
		t.Fatalf("change=%+v commits=%d", change, len(*log))
	}
	doc, err := s.engine.Document(ctx, change.Ref, "Valve")
	if err != nil || !strings.Contains(doc.Text, "blue valve") {
		t.Fatalf("patch missing: %v", err)
	}
	checkStale()
	a := article()
	a.Markdown = strings.Replace(a.Markdown, "Balloon recovery", "Pump repair", 1)
	if _, err = s.Call(ctx, "knowledge_create", payload(a)); err == nil || !strings.Contains(err.Error(), "stale: the evidence is too old") {
		t.Fatalf("stale create: %v", err)
	}

	// Newer evidence dates the page again, however it is marked up. A day no place has reached does not.
	if _, err = s.Call(ctx, "knowledge_patch", payload(map[string]any{"ref": change.Ref, "edits": []map[string]string{
		{"append": "Evidence", "text": "- **2027-01-01 09:30** `live_test`: Checked again.\n- 2027-01-04 planned."}}})); err != nil {
		t.Fatal(err)
	}
	v, err = s.Call(ctx, "knowledge_search", payload(map[string]string{"query": "Balloon recovery"}))
	if hit := v.(knowledge.Results).TopHit; err != nil || hit == nil || hit.Stale || hit.LastConfirmed != "2027-01-01" {
		t.Fatalf("freshness after new evidence: %+v %v", hit, err)
	}
}

// What a search shows of a page is not in its text, so a read shows it and a patch can correct it.
func TestTheSummarySearchShowsCanBeSeenAndCorrected(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	a := article()
	a.Markdown = strings.Replace(a.Markdown, "old valve", "old valve "+strings.Repeat("balloon ", 560), 1)
	if _, err := s.Call(t.Context(), "knowledge_create", payload(a)); err != nil {
		t.Fatal(err)
	}
	const page = "knowledge/entities/runbooks/balloon-recovery.md"
	read := func(args map[string]string) knowledge.Document {
		t.Helper()
		args["ref"] = page
		v, err := s.Call(t.Context(), "knowledge_read", payload(args))
		if err != nil {
			t.Fatal(err)
		}
		return v.(knowledge.Document)
	}
	first := read(map[string]string{})
	if first.Summary != "\u6c14\u7403\u6062\u590d Balloon recovery" {
		t.Fatalf("summary = %q", first.Summary)
	}
	if read(map[string]string{"section": "Evidence"}).Summary != "" || read(map[string]string{"cursor": first.Cursor}).Summary != "" {
		t.Error("a part of the page repeats its summary")
	}
	patch := func(args map[string]any) (string, bool) {
		args["ref"] = first.Ref
		return s.Text(t.Context(), "knowledge_patch", payload(args))
	}
	if text, failed := patch(map[string]any{"summary": "Pumps only"}); !failed || !strings.Contains(text, "in both Chinese and English") {
		t.Errorf("a summary in one language: %s", text)
	}
	if text, failed := patch(map[string]any{}); !failed || !strings.Contains(text, "at least one edit, a summary or topics") {
		t.Errorf("an empty patch: %s", text)
	}
	if text, failed := patch(map[string]any{"summary": "\u6c14\u7403\n violet balloon"}); failed {
		t.Fatal(text)
	}
	v, err := s.Call(t.Context(), "knowledge_search", payload(map[string]string{"query": "violet balloon"}))
	if hit := v.(knowledge.Results).TopHit; err != nil || hit == nil || hit.Summary != "\u6c14\u7403 violet balloon" || read(map[string]string{}).Summary != hit.Summary {
		t.Fatalf("search shows %+v %v", hit, err)
	}
}

func TestTodayIsNoFutureDateAheadOfUTC(t *testing.T) {
	t.Parallel()
	s, _ := serverWithClock(t, func() time.Time { return time.Date(2026, 1, 2, 18, 0, 0, 0, time.UTC) })
	a := article()
	a.Markdown += "\n- 2026-01-03 test And again.\n- 2026-01-03\n- 2026-01-02 doc Read before that."
	if text, failed := s.Text(t.Context(), "knowledge_create", payload(a)); failed {
		t.Fatal(text)
	}
	v, err := s.Call(t.Context(), "knowledge_search", payload(map[string]string{"query": "Balloon recovery"}))
	if hit := v.(knowledge.Results).TopHit; err != nil || hit == nil || hit.LastConfirmed != "2026-01-03" {
		t.Fatalf("the newest evidence does not date the page: %+v %v", hit, err)
	}
}

// Imported material waits to be confirmed. Its date says when it came in, not that it is true.
func TestImportedMaterialConfirmsNothing(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	s, _ := serverWithClock(t, func() time.Time { return now })
	result, err := s.Call(t.Context(), "knowledge_create", payload(article()))
	if err != nil {
		t.Fatal(err)
	}
	now = now.AddDate(1, 0, 0)
	if _, err := s.Call(t.Context(), "knowledge_patch", payload(map[string]any{"ref": result.(knowledge.ChangeResult).Ref,
		"edits": []map[string]string{{"append": "Evidence", "text": "- `2027-01-01` | `migrated` | Copied over."}}})); err != nil {
		t.Fatal(err)
	}
	v, err := s.Call(t.Context(), "knowledge_search", payload(map[string]string{"query": "Balloon recovery"}))
	if hit := v.(knowledge.Results).TopHit; err != nil || hit == nil || !hit.Stale || hit.LastConfirmed != "2026-01-01" {
		t.Fatalf("after an import: %+v %v", hit, err)
	}
	a := article()
	a.Markdown = strings.Replace(a.Markdown, "Balloon recovery\n\n", "Pump repair\n\n", 1) + "\n2027-01-01 migrated Copied over."
	if text, failed := s.Text(t.Context(), "knowledge_create", payload(a)); !failed || !strings.Contains(text, "stale: the evidence is too old") {
		t.Fatalf("a page of old and imported evidence: %s", text)
	}
}

func TestKnowledgeStdioCancelsARunningWriteAndRecordsIt(t *testing.T) {
	t.Parallel()
	var block atomic.Bool
	entered := make(chan struct{})
	s, commits := serverWithGit(t, func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) },
		func(ctx context.Context, command string) error {
			if command == "status" && block.CompareAndSwap(true, false) {
				close(entered)
				<-ctx.Done() // a write under way, until its caller gives up on it
				return ctx.Err()
			}
			return nil
		})
	var mu sync.Mutex
	var logged []string
	s.logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	block.Store(true)
	in, feed := io.Pipe()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- s.ServeStdio(t.Context(), in, &out) }()
	send := func(line string) {
		t.Helper()
		if _, err := io.WriteString(feed, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	send(string(payload(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call",
		"params": map[string]any{"name": "knowledge_create", "arguments": article()}})))
	<-entered
	send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	send(`{"jsonrpc":"2.0","id":8,"method":"ping"}`)
	if err := feed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if replies := strings.Split(strings.TrimSpace(out.String()), "\n"); len(replies) != 1 || !strings.Contains(replies[0], `"id":8`) {
		t.Fatalf("a cancelled call was answered: %q", out.String())
	}
	if len(*commits) != 0 {
		t.Fatal("a cancelled write committed")
	}
	last := logged[len(logged)-1]
	for _, field := range []string{"tool=knowledge_create", "lock_wait_ms=", "lock_hold_ms=", "outcome=cancelled"} {
		if !strings.Contains(last, field) {
			t.Errorf("%q lacks %q", last, field)
		}
	}
	// Its locks went with it.
	if _, err := s.Call(t.Context(), "knowledge_create", payload(article())); err != nil || len(*commits) != 1 {
		t.Fatalf("the next write: %v", err)
	}
}

func TestModelResultsLeaveOutEchoesAndKeepMarkdown(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	say := func(name string, args any) string {
		t.Helper()
		text, failed := s.Text(t.Context(), name, payload(args))
		if failed {
			t.Fatalf("%s: %s", name, text)
		}
		return text
	}
	without := func(text string, keys ...string) {
		t.Helper()
		for _, key := range keys {
			if strings.Contains(text, `"`+key+`"`) {
				t.Errorf("%s in %s", key, text)
			}
		}
	}
	a := article()
	a.Markdown = strings.Replace(a.Markdown, "old valve", "<old> valve && gauge", 1)
	a.Preview = true
	preview := say("knowledge_create", a)
	if !strings.Contains(preview, `"changed_paths":["knowledge/entities/runbooks/balloon-recovery.md"]`) {
		t.Errorf("a preview does not name the page: %s", preview)
	}
	a.Preview = false
	created := say("knowledge_create", a)
	without(created, "changed_paths", "recall")
	found := say("knowledge_search", map[string]string{"query": "Balloon recovery valve"})
	without(found, "query", "focus", "next_queries", "rank", "line_start", "role", "match_type", "source")
	if !strings.Contains(found, `"heading":"Valve"`) || !strings.Contains(found, "<old> valve && gauge") {
		t.Errorf("search: %s", found)
	}
	var page knowledge.Document
	text := say("knowledge_read", map[string]string{"ref": "knowledge/entities/runbooks/balloon-recovery.md"})
	if !strings.Contains(text, "<old> valve && gauge") || json.Unmarshal([]byte(text), &page) != nil {
		t.Fatalf("read: %s", text)
	}
	without(say("knowledge_patch", map[string]any{"ref": page.Ref, "edits": []map[string]string{{"old": "<old> valve && gauge", "new": "valve"}}}), "changed_paths", "recall")

	// A refusal says which question failed, and does not call itself ok.
	a.Markdown = strings.Replace(a.Markdown, "Balloon recovery", "Pump repair", 1)
	a.Questions = append(a.Questions, "xylophone")
	refused, failed := s.Text(t.Context(), "knowledge_create", payload(a))
	if !failed || !strings.Contains(refused, `"recall":[{"query":"xylophone","matched":false}]`) || !strings.Contains(refused, `"status":"rejected"`) {
		t.Errorf("refusal: %s", refused)
	}
}

func TestPatchAddsUnderAHeadingAndRemovesASection(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	result, err := s.Call(t.Context(), "knowledge_create", payload(article()))
	if err != nil {
		t.Fatal(err)
	}
	ref := result.(knowledge.ChangeResult).Ref
	if result, err = s.Call(t.Context(), "knowledge_patch", payload(map[string]any{"ref": ref, "edits": []map[string]string{
		{"section": "Valve", "text": " "}, {"append": "Evidence", "text": "2026-01-02 test Checked it again."}}})); err != nil {
		t.Fatal(err)
	}
	doc, err := s.engine.Document(t.Context(), result.(knowledge.ChangeResult).Ref, "")
	if want := "# Balloon recovery\n\n\u6c14\u7403\u6062\u590d Balloon recovery\n\n## Evidence\n2026-01-01 test Checked the pressure.\n\n2026-01-02 test Checked it again.\n"; err != nil || doc.Text != want {
		t.Fatalf("page = %q, %v", doc.Text, err)
	}
}

func TestScanGoesOnWhereItStoppedAcrossAWrite(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	var refs []string
	for _, title := range []string{"Alpha pump", "Beta pump"} {
		a := article()
		a.Markdown = strings.Replace(a.Markdown, "Balloon recovery\n", title+"\n", 1)
		a.Markdown = strings.Replace(a.Markdown, "old valve.", "old valve."+strings.Repeat("\n- marker", 40), 1)
		a.Questions[1] = title
		result, err := s.Call(t.Context(), "knowledge_create", payload(a))
		if err != nil {
			t.Fatal(err)
		}
		refs = append(refs, result.(knowledge.ChangeResult).Ref)
	}
	scan := func(cursor string) ([]knowledge.Match, string) {
		t.Helper()
		page, err := s.Call(t.Context(), "knowledge_scan", payload(map[string]string{"match": "marker", "cursor": cursor}))
		if err != nil {
			t.Fatal(err)
		}
		next, _ := page.(map[string]any)["cursor"].(string)
		return page.(map[string]any)["matches"].([]knowledge.Match), next
	}
	first, next := scan("")
	if len(first) != 50 || next == "" {
		t.Fatalf("first page: %d matches, cursor %q", len(first), next)
	}
	if _, err := s.Call(t.Context(), "knowledge_patch", payload(map[string]any{"ref": refs[0], "edits": []map[string]string{{"append": "More", "text": "marker\n\nmarker"}}})); err != nil {
		t.Fatal(err)
	}
	second, end := scan(next)
	if len(second) != 30 || end != "" || second[0].Path != first[49].Path || second[0].Line != first[49].Line+1 {
		t.Fatalf("second page: %d matches from %+v, after %+v", len(second), second[0], first[49])
	}
	if _, err := s.Call(t.Context(), "knowledge_scan", payload(map[string]string{"match": "valve", "cursor": next})); err == nil {
		t.Fatal("another scan accepted the cursor")
	}
}

func TestRefusedWritesSayWhatToChange(t *testing.T) {
	t.Parallel()
	s, commits := testServer(t)
	a := article()
	a.Markdown = strings.Replace(a.Markdown, "Inspect the old valve.", "Inspect the old valve. Close the valve.\n\n### Steps\nTurn left.\n\n## Return\n### Steps\nTurn right.", 1)
	result, err := s.Call(t.Context(), "knowledge_create", payload(a))
	if err != nil {
		t.Fatal(err)
	}
	ref := result.(knowledge.ChangeResult).Ref
	const key = "AKIAABCDEFGHIJKLMNOP"
	type edits []map[string]string
	ok := map[string]string{"old": "Turn left.", "new": "Turn slowly left."}
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing text", map[string]any{"ref": ref, "edits": edits{ok, {"old": "new valve", "new": "x"}}}, "edit 2 of 2: the old text is not on the page"},
		{"repeated text", map[string]any{"ref": ref, "edits": edits{{"old": "valve.", "new": "x"}}}, "edit 1 of 1: the old text occurs 2 times"},
		{"missing section", map[string]any{"ref": ref, "edits": edits{{"section": "Valves", "text": "x"}}}, `no section "Valves"; the page has: "Balloon recovery" | "Valve" | "Steps" | "Return" | "Steps" | "Evidence"`},
		{"repeated section", map[string]any{"ref": ref, "edits": edits{{"section": "Steps", "text": "x"}}}, `2 sections are called "Steps"`},
		{"nothing to append", map[string]any{"ref": ref, "edits": edits{{"append": "Valve", "text": " "}}}, "use exactly one edit pair"},
		{"text for a heading", map[string]any{"ref": ref, "edits": edits{{"append": "Vent\nOpen it.", "text": "x"}}}, "a heading is one line"},
		{"credential", map[string]any{"ref": ref, "edits": edits{{"append": "Access", "text": "Use " + key + " here."}}}, `remove it from: "Use [REDACTED_AWS_ACCESS_KEY] here."`},
		{"mark of a read", map[string]any{"ref": ref, "edits": edits{{"append": "Access", "text": "Use [REDACTED_API_KEY]."}}}, "[REDACTED] mark"},
		{"new question", map[string]any{"ref": ref, "edits": edits{ok}, "verify": []string{"xylophone"}}, `question \"xylophone\" does not find the page`},
		{"bare path", map[string]any{"ref": "knowledge/entities/runbooks/balloon-recovery.md", "edits": edits{ok}}, "needs the ref a read returned"},
		{"unknown argument", map[string]any{"ref": ref, "edits": edits{ok}, "force": true}, `unknown field "force"`},
	} {
		text, failed := s.Text(t.Context(), "knowledge_patch", payload(tc.args))
		if !failed || !strings.Contains(text, tc.want) || strings.Contains(text, key) {
			t.Errorf("%s: %s", tc.name, text)
		}
	}
	if text, failed := s.Text(t.Context(), "knowledge_read", payload(map[string]string{"ref": ref, "section": "Vent"})); !failed || !strings.Contains(text, `the page has: "Balloon recovery" | "Valve"`) {
		t.Errorf("read of a missing section: %s", text)
	}
	if len(*commits) != 1 {
		t.Fatalf("a refused write committed: %v", *commits)
	}
}

func TestPatchSectionAppendDisputeAndHistoricalSections(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	s, _ := serverWithClock(t, func() time.Time { return now })

	a := article()
	a.Markdown = strings.Replace(a.Markdown, "## Valve\nInspect the old valve.", "## Valve\nInspect the old valve.\n\n## Historical notes\nOld procedure.\n\n## \u5df2\u53d6\u4ee3\u65b9\u6848\nLegacy flow.", 1)
	res, err := s.Call(ctx, "knowledge_create", payload(a))
	if err != nil {
		t.Fatal(err)
	}
	ref := res.(knowledge.ChangeResult).Ref

	// Natural section + append syntax succeeds and flags historical/superseded sections in receipt hint.
	patched, err := s.Call(ctx, "knowledge_patch", payload(map[string]any{
		"ref": ref,
		"edits": []map[string]string{
			{"section": "Valve", "append": "Check seals too."},
		},
	}))
	if err != nil {
		t.Fatalf("section+append failed: %v", err)
	}
	ch := patched.(knowledge.ChangeResult)
	if !strings.Contains(ch.Hint, "Historical notes") || !strings.Contains(ch.Hint, "\u5df2\u53d6\u4ee3\u65b9\u6848") {
		t.Fatalf("expected historical section hint, got %q", ch.Hint)
	}
	ref = ch.Ref

	// Trimming historical sections clears the hint.
	trimmed, err := s.Call(ctx, "knowledge_patch", payload(map[string]any{
		"ref": ref,
		"edits": []map[string]string{
			{"section": "Historical notes", "text": ""},
			{"section": "\u5df2\u53d6\u4ee3\u65b9\u6848", "text": ""},
		},
	}))
	if err != nil {
		t.Fatalf("trim historical sections: %v", err)
	}
	if hint := trimmed.(knowledge.ChangeResult).Hint; hint != "" {
		t.Fatalf("unexpected hint after trimming historical sections: %q", hint)
	}
	ref = trimmed.(knowledge.ChangeResult).Ref

	// Dispute combined with edits is refused.
	if _, err := s.Call(ctx, "knowledge_patch", payload(map[string]any{
		"ref":     ref,
		"dispute": "Valve pressure changed",
		"edits":   []map[string]string{{"old": "old valve", "new": "new valve"}},
	})); err == nil {
		t.Fatal("accepted dispute combined with edits")
	}

	// Standalone disputes keep at most 3 entries (rotating oldest), show count in search and check line before text on read.
	for _, note := range []string{"first claim wrong", "second claim wrong", "third claim wrong", "fourth claim wrong"} {
		v, err := s.Call(ctx, "knowledge_patch", payload(map[string]any{"ref": ref, "dispute": note}))
		if err != nil {
			t.Fatalf("dispute %q: %v", note, err)
		}
		ref = v.(knowledge.ChangeResult).Ref
	}
	searchRes, err := s.Call(ctx, "knowledge_search", payload(map[string]string{"query": "Balloon recovery"}))
	if err != nil || searchRes.(knowledge.Results).TopHit == nil || searchRes.(knowledge.Results).TopHit.Disputed != 3 {
		t.Fatalf("search disputed count = %+v, err=%v", searchRes, err)
	}
	readJSON, failed := s.Text(ctx, "knowledge_read", payload(map[string]string{"ref": ref}))
	if failed {
		t.Fatalf("read disputed page: %s", readJSON)
	}
	if strings.Index(readJSON, `"check":`) < 0 || strings.Index(readJSON, `"check":`) > strings.Index(readJSON, `"text":`) {
		t.Fatalf("check line must precede text in knowledge_read: %s", readJSON)
	}
	if strings.Contains(readJSON, "first claim wrong") || !strings.Contains(readJSON, "Disputed 2026-01-02: fourth claim wrong") {
		t.Fatalf("disputed cap/format wrong: %s", readJSON)
	}

	// Edit without new evidence preserves disputes; edit with new valid evidence auto-clears them.
	noEv, err := s.Call(ctx, "knowledge_patch", payload(map[string]any{
		"ref":   ref,
		"edits": []map[string]string{{"old": "old valve", "new": "brass valve"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	ref = noEv.(knowledge.ChangeResult).Ref
	docStill, err := s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": ref}))
	if err != nil || !strings.Contains(docStill.(knowledge.Document).Check, "Disputed 2026-01-02: fourth claim wrong") {
		t.Fatalf("dispute cleared without new evidence: %+v %v", docStill, err)
	}

	withEv, err := s.Call(ctx, "knowledge_patch", payload(map[string]any{
		"ref": ref,
		"edits": []map[string]string{
			{"section": "Evidence", "append": "- 2026-01-02 code Verified valve replacement in code."},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	ref = withEv.(knowledge.ChangeResult).Ref
	docClean, err := s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": ref}))
	if err != nil || strings.Contains(docClean.(knowledge.Document).Check, "Disputed") {
		t.Fatalf("dispute not cleared after new evidence: %+v %v", docClean, err)
	}
}

func TestKnowledgeReadAcceptsEntityIDShorthand(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	ctx := t.Context()
	a := article()
	a.Markdown = strings.Replace(a.Markdown, "old valve", "old valve "+strings.Repeat("balloon ", 560), 1)
	created, err := s.Call(ctx, "knowledge_create", payload(a))
	if err != nil {
		t.Fatal(err)
	}
	wantRef := created.(knowledge.ChangeResult).Ref

	// Reading by entity ID shorthand returns the canonical versioned ref and identical body.
	v, err := s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": "runbook:balloon-recovery"}))
	if err != nil {
		t.Fatalf("read by entity id: %v", err)
	}
	doc := v.(knowledge.Document)
	if doc.Ref != wantRef || !strings.Contains(doc.Text, "Balloon recovery") || doc.Cursor == "" {
		t.Fatalf("entity id read = %+v, want ref %q", doc, wantRef)
	}

	// Section reads and cursor continuations also work with entity IDs.
	secV, err := s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": "runbook:balloon-recovery", "section": "Evidence"}))
	if err != nil || !strings.Contains(secV.(knowledge.Document).Text, "Checked the pressure") {
		t.Fatalf("entity id section read = %+v, err=%v", secV, err)
	}
	contV, err := s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": "runbook:balloon-recovery", "cursor": doc.Cursor}))
	if err != nil || contV.(knowledge.Document).Ref != wantRef {
		t.Fatalf("entity id cursor continuation = %+v, err=%v", contV, err)
	}

	// Unknown entity ID fails cleanly with not found; invalid paths still reject.
	if _, err := s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": "runbook:does-not-exist"})); !errors.Is(err, knowledge.ErrPageNotFound) {
		t.Fatalf("missing entity id err = %v, want ErrPageNotFound", err)
	}
	if _, err := s.Call(ctx, "knowledge_read", payload(map[string]string{"ref": "../secret.md"})); err == nil || errors.Is(err, knowledge.ErrPageNotFound) {
		t.Fatalf("traversal path err = %v", err)
	}
}
