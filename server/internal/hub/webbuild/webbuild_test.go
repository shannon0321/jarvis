package webbuild

import (
	"encoding/json"
	"io/fs"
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
	disk, builtIn := site.Current()
	if disk == nil || builtIn || site.Build() != "/assets/main-DISK1.js" {
		t.Fatalf("a newer data dir copy: built-in %v, build %q", builtIn, site.Build())
	}
	disk.Close()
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

// A forward exchange and its prepared reverse have identical sizes and times.
// The later binary must not shadow either one or mask a damaged rollback.
func TestManagedGenerationsBindTheShellAndEntryAcrossExchanges(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	live := filepath.Join(home, "web")
	when := time.Unix(123, 0)
	site := New(live, fstest.MapFS{
		"index.html": {Data: []byte(shell("main-EMBED.js"))},
		StampFile:    {Data: []byte(`{"built_at":"2099-01-01T00:00:00Z"}`)},
	})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	prepare := func(dir, name string) {
		must(os.MkdirAll(filepath.Join(dir, ".vite"), 0755))
		must(os.MkdirAll(filepath.Join(dir, "assets"), 0755))
		writeCopy(t, dir, name, when)
		must(os.Chtimes(filepath.Join(dir, "index.html"), when, when))
		manifest := []byte(`{"index.html":{"file":"assets/` + name + `","isEntry":true}}`)
		must(os.WriteFile(filepath.Join(dir, ".vite/manifest.json"), manifest, 0644))
		must(os.WriteFile(filepath.Join(dir, "assets", name), []byte(name), 0644))
		marker, err := json.Marshal(map[string]string{"index": digest([]byte(shell(name))), "manifest": digest(manifest), "entry": digest([]byte(name))})
		must(err)
		must(os.WriteFile(filepath.Join(dir, GenerationFile), marker, 0644))
	}
	prepare(live, "main-AAAA.js")
	first, embedded := site.Current()
	if embedded || first == nil || first.Entry != "/assets/main-AAAA.js" {
		t.Fatalf("initial generation: %v", first)
	}
	defer first.Close()
	before := filepath.Join(home, "before")
	must(os.Rename(live, before))
	prepare(live, "main-BBBB.js")
	if site.Build() != "/assets/main-BBBB.js" || Entry(first.Index) != first.Entry {
		t.Fatal("exchange mixed generations")
	}
	if body, err := fs.ReadFile(first.Files, "assets/main-AAAA.js"); err != nil || string(body) != "main-AAAA.js" {
		t.Fatalf("in-flight read followed the exchanged directory: %q, %v", body, err)
	}
	must(os.Rename(live, filepath.Join(home, "after")))
	must(os.Rename(before, live))
	if site.Build() != first.Entry {
		t.Fatal("rollback lost the original generation")
	}
	for _, name := range []string{".vite/manifest.json", "assets/main-AAAA.js"} {
		file := filepath.Join(live, name)
		data, err := os.ReadFile(file)
		must(err)
		must(os.Chtimes(file, when, when))
		if site.Build() != first.Entry {
			t.Fatal("failed to prime cache")
		}
		must(os.WriteFile(file, make([]byte, len(data)), 0644))
		must(os.Chtimes(file, when, when))
		if site.Build() != "" {
			t.Fatalf("advertised corrupt %s", name)
		}
		must(os.Remove(file))
		if site.Build() != "" {
			t.Fatalf("advertised missing %s", name)
		}
		must(os.WriteFile(file, data, 0644))
		if site.Build() != first.Entry {
			t.Fatalf("did not recover %s", name)
		}
	}
	must(os.WriteFile(filepath.Join(live, "index.html"), []byte(shell("main-CCCC.js")), 0644))
	if site.Build() != "" {
		t.Fatal("a mismatched shell was served")
	}
	must(os.Remove(filepath.Join(live, "index.html")))
	if current, _ := site.Current(); current != nil {
		t.Fatal("embedded shell masked a missing deployment")
	}
}

func TestManagedAuthoritySurvivesColdStartAndLegacyRollback(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	live := filepath.Join(home, "web")
	embedded := fstest.MapFS{"index.html": {Data: []byte(shell("embedded.js"))}, StampFile: {Data: []byte(`{"built_at":"2099-01-01T00:00:00Z"}`)}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(home, ".web-managed"), nil, 0644))
	if site, _ := New(live, embedded).Current(); site != nil {
		t.Fatal("embedded fallback for absent managed tree")
	}
	must(os.MkdirAll(filepath.Join(live, "assets"), 0755))
	writeCopy(t, live, "legacy.js", time.Unix(0, 0))
	if site, _ := New(live, embedded).Current(); site != nil {
		t.Fatal("unverified shell for missing record")
	}
	must(os.WriteFile(filepath.Join(live, "assets/legacy.js"), []byte("old"), 0644))
	record, err := json.Marshal(map[string]string{"index": digest([]byte(shell("legacy.js"))), "manifest": "", "entry": digest([]byte("old"))})
	must(err)
	must(os.WriteFile(filepath.Join(live, GenerationFile), record, 0644))
	if got := New(live, embedded).Build(); got != "/assets/legacy.js" {
		t.Fatalf("pre-manifest rollback served %q", got)
	}
}
