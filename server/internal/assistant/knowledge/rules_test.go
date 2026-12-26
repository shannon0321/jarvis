package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
)

func newRulesTestDomain(t *testing.T) (*Domain, *engine.Engine) {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	head := 0
	fakeGit := func(_ context.Context, wd string, args ...string) (string, error) {
		switch args[0] {
		case "rev-parse":
			switch args[1] {
			case "--show-toplevel":
				return wd + "\n", nil
			case "--absolute-git-dir":
				return gitDir + "\n", nil
			}
			return "c" + strconv.Itoa(head) + "\n", nil
		case "symbolic-ref":
			return "knowledge\n", nil
		case "commit":
			head++
		case "status", "add":
		default:
			return "", errors.New("unexpected git command " + args[0])
		}
		return "", nil
	}
	now := func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) }
	store := engine.New(engine.Options{StateDir: filepath.Join(dir, "state"), Git: fakeGit, Now: now})
	if err := store.Configure(t.Context(), engine.Store{Mode: "local", Path: repo}); err != nil {
		t.Fatal(err)
	}
	return New(Dependencies{Store: store, Now: now}), store
}

func TestRulesRouteClearsAndRestoresDispute(t *testing.T) {
	t.Parallel()
	d, store := newRulesTestDomain(t)
	_, err := store.Create(t.Context(), engine.Article{
		Domain:    "tooling",
		Markdown:  "# Simplicity first\n\n先做减法 simplicity first.\n",
		Questions: []string{"先做减法", "simplicity first"},
		Rule:      &engine.RuleWrite{Rule: "Delete before you add.", AppliesTo: "global", Replaces: "none", Proof: "“Delete before you add.”"},
	}, "test/owner")
	if err != nil {
		t.Fatal(err)
	}
	const page = "knowledge/entities/decisions/simplicity-first.md"
	doc, err := store.Document(t.Context(), page, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Patch(t.Context(), doc.Ref, engine.PagePatch{Dispute: "Agent asked for a fallback switch"}, "test/worker"); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	d.Register(func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, h) }, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Access") == "guest" {
			w.WriteHeader(http.StatusForbidden)
			return false
		}
		return true
	})
	call := func(method, body string, guest bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/assistant/knowledge/rules", strings.NewReader(body))
		if guest {
			r.Header.Set("Access", "guest")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}

	if w := call(http.MethodPost, `{"op":"clear_dispute","page":"`+page+`"}`, true); w.Code != http.StatusForbidden {
		t.Fatalf("guest status = %d, want 403", w.Code)
	}

	// GET lists the disputed rule and omits cleared_disputed.
	getW := call(http.MethodGet, "", false)
	var before assistantwire.KnowledgeRules
	if getW.Code != http.StatusOK || json.Unmarshal(getW.Body.Bytes(), &before) != nil {
		t.Fatalf("GET rules: %d %s", getW.Code, getW.Body)
	}
	if len(before.Rules) != 1 || len(before.Rules[0].Disputed) != 1 || strings.Contains(getW.Body.String(), "cleared_disputed") {
		t.Fatalf("unexpected GET rules: %+v raw=%s", before, getW.Body)
	}
	wantDisputed := slices.Clone(before.Rules[0].Disputed)

	// clear_dispute clears the dispute atomically, keeps the rule active, and returns cleared_disputed.
	clearW := call(http.MethodPost, `{"op":"clear_dispute","page":"`+page+`"}`, false)
	var afterClear assistantwire.KnowledgeRules
	if clearW.Code != http.StatusOK || json.Unmarshal(clearW.Body.Bytes(), &afterClear) != nil {
		t.Fatalf("clear_dispute: %d %s", clearW.Code, clearW.Body)
	}
	if len(afterClear.Rules) != 1 || afterClear.Rules[0].Rule != "Delete before you add." || len(afterClear.Rules[0].Disputed) != 0 {
		t.Fatalf("rule after clear_dispute = %+v", afterClear.Rules)
	}
	if !slices.Equal(afterClear.ClearedDisputed, wantDisputed) {
		t.Fatalf("cleared_disputed = %q, want %q", afterClear.ClearedDisputed, wantDisputed)
	}

	// Second clear_dispute fails with 400 knowledge_rule_refused.
	againW := call(http.MethodPost, `{"op":"clear_dispute","page":"`+page+`"}`, false)
	if againW.Code != http.StatusBadRequest || !strings.Contains(againW.Body.String(), "knowledge_rule_refused") {
		t.Fatalf("second clear_dispute = %d %s", againW.Code, againW.Body)
	}

	// restore_dispute without disputed notes is rejected with 400.
	emptyRestore := call(http.MethodPost, `{"op":"restore_dispute","page":"`+page+`"}`, false)
	if emptyRestore.Code != http.StatusBadRequest || !strings.Contains(emptyRestore.Body.String(), "knowledge_rule_refused") {
		t.Fatalf("empty restore_dispute = %d %s", emptyRestore.Code, emptyRestore.Body)
	}

	// restore_dispute restores the cleared dispute notes cleanly.
	restoreBody, _ := json.Marshal(assistantwire.KnowledgeRuleRequest{
		Op:       assistantwire.KnowledgeRuleRestoreDispute,
		Page:     page,
		Disputed: afterClear.ClearedDisputed,
	})
	restoreW := call(http.MethodPost, string(restoreBody), false)
	var afterRestore assistantwire.KnowledgeRules
	if restoreW.Code != http.StatusOK || json.Unmarshal(restoreW.Body.Bytes(), &afterRestore) != nil {
		t.Fatalf("restore_dispute: %d %s", restoreW.Code, restoreW.Body)
	}
	if len(afterRestore.Rules) != 1 || !slices.Equal(afterRestore.Rules[0].Disputed, wantDisputed) || len(afterRestore.ClearedDisputed) != 0 {
		t.Fatalf("after restore_dispute = %+v", afterRestore)
	}

	// Re-restoring when already disputed returns 409 knowledge_rule_changed.
	conflictW := call(http.MethodPost, string(restoreBody), false)
	if conflictW.Code != http.StatusConflict || !strings.Contains(conflictW.Body.String(), "knowledge_rule_changed") {
		t.Fatalf("conflict restore_dispute = %d %s", conflictW.Code, conflictW.Body)
	}
}
