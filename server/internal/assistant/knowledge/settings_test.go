package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
)

func TestKnowledgeSettingsOnlyExposesRedactedRevisionAndFencesChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0700); err != nil {
		t.Fatal(err)
	}
	fakeGit := func(_ context.Context, wd string, args ...string) (string, error) {
		switch args[0] {
		case "rev-parse":
			switch args[1] {
			case "--show-toplevel":
				return wd + "\n", nil
			case "--absolute-git-dir":
				return gitDir + "\n", nil
			}
		case "symbolic-ref":
			return "knowledge\n", nil
		}
		return "", nil
	}
	d := New(Dependencies{Store: engine.New(engine.Options{StateDir: filepath.Join(dir, "state"), Git: fakeGit})})
	mux := http.NewServeMux()
	d.Register(func(pattern string, handler http.HandlerFunc) { mux.Handle(pattern, handler) }, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Access") == "owner" {
			return true
		}
		w.WriteHeader(http.StatusForbidden)
		return false
	})
	request := func(method, access, revision string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(assistantwire.KnowledgeStoreConfig{Mode: "local", Checkout: repo, Branch: "knowledge", Revision: revision})
		r := httptest.NewRequest(method, "/api/v1/assistant/knowledge/store", strings.NewReader(string(body)))
		r.Header.Set("Access", access)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if response := request("PUT", "guest", ""); response.Code != http.StatusForbidden {
		t.Fatalf("guest response = %d", response.Code)
	}
	created := request("PUT", "owner", "")
	var status assistantwire.KnowledgeStoreStatus
	if created.Code != http.StatusOK || json.Unmarshal(created.Body.Bytes(), &status) != nil ||
		!status.Mounted || status.Revision == "" || strings.Contains(created.Body.String(), repo) {
		t.Fatalf("mounted status missing or includes checkout path")
	}
	if stale := request("PUT", "owner", ""); stale.Code != http.StatusConflict {
		t.Fatalf("stale update response = %d", stale.Code)
	}
	if status := request("GET", "guest", ""); status.Code != http.StatusForbidden {
		t.Fatalf("guest read response = %d", status.Code)
	}
}

// persona_settings knowledge.store reads a value as the route reads a body, and refuses credentials, unknown fields
// and what the store would refuse before anything is touched.
func TestKnowledgeDecodeConfigRefusesCredentialsBeforeTouchingAnything(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	calls := 0
	d := New(Dependencies{Store: engine.New(engine.Options{StateDir: filepath.Join(dir, "state"),
		Git: func(context.Context, string, ...string) (string, error) { calls++; return "", nil }})})
	for _, bad := range []string{
		`{"mode":"remote","checkout":"/tmp/kb","remote_url":"https://user:secret@example.test/kb.git","revision":""}`,
		`{"mode":"remote","checkout":"/tmp/kb","remote_url":"https://user@example.test/kb.git","revision":""}`,
		`{"mode":"remote","checkout":"/tmp/kb","remote_url":"https://example.test/kb.git","token":"secret","revision":""}`,
		`{"mode":"local","checkout":"relative","branch":"-x","revision":""}`,
		`{"mode":"cloud","revision":""}`,
		`[]`,
	} {
		if _, err := d.DecodeConfig(json.RawMessage(bad)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if cfg, err := d.DecodeConfig(json.RawMessage(`{"mode":"remote","checkout":"/tmp/kb","remote_url":"https://example.test/kb.git","revision":"r"}`)); err != nil || cfg.Revision != "r" {
		t.Fatalf("a valid remote: %+v %v", cfg, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state")); calls != 0 || !os.IsNotExist(err) {
		t.Fatalf("checking touched the store: %d git calls, state %v", calls, err)
	}
}
