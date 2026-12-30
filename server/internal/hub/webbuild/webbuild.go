// Package webbuild resolves a hub's web generation. A managed deployment owns
// the shell, even when a binary embeds a newer client. Open tabs identify that
// shell by its Vite entry, as in web/src/lib/web-shell.ts.
package webbuild

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// Header carries the build on the hub's API answers; absent while the hub serves no web client.
const Header = "X-Persona-Build"

// StampFile is where the web build writes when it was made (web/vite.config.ts `buildStamp`): {"built_at": RFC 3339}.
// A dot file, so it is never served.
const StampFile = ".build.json"

var (
	scriptTag  = lazyre.New(`(?i)<script\b[^>]*>`)
	moduleType = lazyre.New(`(?i)\btype=["']?module\b`)
	assetSrc   = lazyre.New(`(?i)\bsrc=["']?\.?(/assets/[^"'\s?#>]+)`)
)

// Entry is the entry script a shell loads ("/assets/index-<hash>.js": its first module script under assets/), "" when
// it has none (not the app's shell).
func Entry(index []byte) string {
	for _, tag := range scriptTag.FindAllString(string(index), -1) {
		if !moduleType.MatchString(tag) {
			continue
		}
		if m := assetSrc.FindStringSubmatch(tag); m != nil {
			return m[1]
		}
	}
	return ""
}

// BuiltAt is when the copy in site was built, from its StampFile; zero when it has none (a build from before it) or
// it cannot be read.
func BuiltAt(site fs.FS) time.Time {
	b, err := fs.ReadFile(site, StampFile)
	if err != nil {
		return time.Time{}
	}
	var stamp struct {
		BuiltAt time.Time `json:"built_at"`
	}
	if json.Unmarshal(b, &stamp) != nil {
		return time.Time{}
	}
	return stamp.BuiltAt
}

// GenerationFile is written by publish_web.prepare inside the directory it exchanges.
const GenerationFile = ".web-generation.json"

// Generation binds the shell bytes and the entry named on HTTP responses.
type Generation struct {
	Files    fs.FS
	Index    []byte
	Entry    string
	ModTime  time.Time // legacy Last-Modified validator
	identity string
}

// Managed reports whether the deployment has a verified generation record.
func (g *Generation) Managed() bool { return g.identity != "" }

// Site caches one verified disk generation. A directory exchange can happen
// between any two requests, including a rollback to an older build.
type Site struct {
	Dir      string
	embedded *Generation
	builtIn  time.Time
	disk     atomic.Pointer[Generation]
}

func New(dir string, embedded fs.FS) *Site {
	s := &Site{Dir: dir}
	if embedded != nil {
		if index, err := fs.ReadFile(embedded, "index.html"); err == nil {
			s.embedded = &Generation{Files: embedded, Index: index, Entry: Entry(index)}
			s.builtIn = BuiltAt(embedded)
		}
	}
	return s
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *Site) managed(site fs.FS, marker, index []byte) *Generation {
	identity := string(marker)
	if cached := s.disk.Load(); cached != nil && cached.identity == identity && bytes.Equal(cached.Index, index) {
		return cached
	}
	var expected struct{ Index, Manifest, Entry string }
	if json.Unmarshal(marker, &expected) != nil || digest(index) != expected.Index {
		return nil
	}
	manifest, err := fs.ReadFile(site, ".vite/manifest.json")
	if err != nil || digest(manifest) != expected.Manifest {
		return nil
	}
	entry := Entry(index)
	script, err := fs.ReadFile(site, strings.TrimPrefix(entry, "/"))
	if err != nil || digest(script) != expected.Entry {
		return nil
	}
	current := &Generation{Files: os.DirFS(s.Dir), Index: index, Entry: entry, identity: identity}
	s.disk.Store(current)
	return current
}

// Current opens the directory once so the generation record, shell and entry
// cannot cross an atomic exchange. Hashed assets remain addressable at Dir.
func (s *Site) Current() (*Generation, bool) {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		if s.disk.Load() != nil || !os.IsNotExist(err) {
			return nil, false
		}
		return s.embedded, s.embedded != nil
	}
	defer root.Close()
	site := root.FS()
	marker, err := root.ReadFile(GenerationFile)
	index, indexErr := root.ReadFile("index.html")
	if err == nil {
		if indexErr != nil {
			return nil, false
		}
		return s.managed(site, marker, index), false
	}
	if !os.IsNotExist(err) || s.disk.Load() != nil {
		return nil, false
	}
	// Earlier publishers shipped the Vite manifest without a generation record.
	// Asset-only installs have neither and still use their embedded shell.
	_, manifestErr := root.Stat(".vite/manifest.json")
	if indexErr != nil {
		if os.IsNotExist(indexErr) && os.IsNotExist(manifestErr) {
			return s.embedded, s.embedded != nil
		}
		return nil, false
	}
	disk := &Generation{Files: os.DirFS(s.Dir), Index: index, Entry: Entry(index)}
	if manifestErr == nil {
		return disk, false
	}
	st, err := root.Stat("index.html")
	if err != nil {
		return nil, false
	}
	disk.ModTime = st.ModTime()
	if s.embedded != nil {
		built := BuiltAt(site)
		if built.IsZero() {
			built = disk.ModTime
		}
		if s.builtIn.After(built) {
			return s.embedded, true
		}
	}
	return disk, false
}

// Build names the selected generation's entry, or nothing if it cannot be served.
func (s *Site) Build() string {
	if current, _ := s.Current(); current != nil {
		return current.Entry
	}
	return ""
}

// Stamp has next's API answers (paths under /api/) carry Header: the build this hub serves now.
func (s *Site) Stamp(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if build := s.Build(); build != "" {
				w.Header().Set(Header, build)
			}
		}
		next.ServeHTTP(w, r)
	})
}
