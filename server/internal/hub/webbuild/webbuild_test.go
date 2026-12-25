package webbuild

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"
)

func shell(entry string) string {
	return `<!doctype html><html><head><base href="/"><script src="compatibility-bootstrap.js"></script>` +
		`<script type="module" crossorigin src="./assets/` + entry + `"></script>` +
		`<link rel="modulepreload" crossorigin href="./assets/react-AAAA.js"></head><body><div id="root"></div></body></html>`
}

// The build is named as the page names it (web/src/lib/web-shell.ts shellEntry, the same cases as its tests): the
// first module script under assets/; nothing for a page that is not the app's shell or a dev server's.
func TestEntryIsTheShellsModuleScript(t *testing.T) {
	for html, want := range map[string]string{
		shell("main-Fx2JZbl4.js"): "/assets/main-Fx2JZbl4.js",
		`<script src="/x.js"></script><script type=module src="/assets/index-Z.js"></script>`: "/assets/index-Z.js",
		"<html><body><form>Sign in</form></body></html>":                                      "",
		`<script type="module" src="/src/main.tsx"></script>`:                                 "",
	} {
		if got := Entry([]byte(html)); got != want {
			t.Errorf("Entry(%q) = %q, want %q", html, got, want)
		}
	}
}

func writeCopy(t *testing.T, dir, entry string, built time.Time) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(shell(entry)), 0o644); err != nil {
		t.Fatal(err)
	}
	stamp := `{"built_at":"` + built.UTC().Format(time.RFC3339) + `"}`
	if err := os.WriteFile(filepath.Join(dir, StampFile), []byte(stamp), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The build named is the one served: the data dir's copy, unless the built-in one is newer; a new copy swapped into
// the data dir is named at once; neither copy, no build.
func TestBuildFollowsTheCopyServed(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	embedded := fstest.MapFS{
		"index.html": {Data: []byte(shell("main-EMBED.js"))},
		StampFile:    {Data: []byte(`{"built_at":"` + now.Add(-time.Hour).UTC().Format(time.RFC3339) + `"}`)},
	}
	site := New(dir, embedded)
	if _, builtIn := site.Current(); !builtIn || site.Build() != "/assets/main-EMBED.js" {
		t.Fatalf("no data dir copy: built-in %v, build %q", builtIn, site.Build())
	}
	writeCopy(t, dir, "main-DISK1.js", now)
	if _, builtIn := site.Current(); builtIn || site.Build() != "/assets/main-DISK1.js" {
		t.Fatalf("a newer data dir copy: built-in %v, build %q", builtIn, site.Build())
	}
	writeCopy(t, dir, "main-DISK2longer.js", now.Add(time.Minute)) // another size: read again
	if got := site.Build(); got != "/assets/main-DISK2longer.js" {
		t.Fatalf("after deploy.sh web swapped a copy in: build %q", got)
	}
	writeCopy(t, dir, "main-OLD.js", now.Add(-2*time.Hour))
	if _, builtIn := site.Current(); !builtIn || site.Build() != "/assets/main-EMBED.js" {
		t.Fatalf("an older data dir copy: built-in %v, build %q", builtIn, site.Build())
	}
	if none := New(t.TempDir(), nil); none.Build() != "" {
		t.Fatalf("no copy at all: build %q", none.Build())
	}
}

// API answers carry the build, errors too; the rest (the shell, assets) is left as it was.
func TestStampMarksTheAPIsAnswers(t *testing.T) {
	dir := t.TempDir()
	writeCopy(t, dir, "main-STAMP.js", time.Now())
	h := New(dir, nil).Stamp(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/missing" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	for path, want := range map[string]string{
		"/api/v1/health":  "/assets/main-STAMP.js",
		"/api/v1/missing": "/assets/main-STAMP.js",
		"/":               "",
		"/assets/x.js":    "",
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if got := w.Header().Get(Header); got != want {
			t.Errorf("%s: %s = %q, want %q", path, Header, got, want)
		}
	}
}
