// Package webbuild resolves a hub's web generation. A managed deployment owns
// the shell, even when a binary embeds a newer client. Open tabs identify that
// shell by its Vite entry, as in web/src/lib/web-shell.ts.
package webbuild

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/webasset"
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
	root     *os.Root
	Index    []byte
	Entry    string
	ModTime  time.Time // legacy Last-Modified validator
	identity string
	proof    struct {
		Index, Manifest, Entry string
		Brotli                 map[string][2]string
	}
}

// Close releases this request's directory handle. Embedded files have no handle.
func (g *Generation) Close() {
	if g.root != nil {
		g.root.Close()
	}
}

// Managed reports whether the deployment has a verified generation record.
func (g *Generation) Managed() bool { return g.identity != "" }

// Brotli returns the exact bytes verified for this generation. A missing
// optional representation and a damaged published copy are different outcomes.
func (g *Generation) Brotli(name string) ([]byte, error) {
	expected := g.proof.Brotli[name][1]
	if g.Managed() && expected == "" {
		return nil, nil
	}
	data, err := fs.ReadFile(g.Files, name+webasset.BrotliSuffix)
	if !g.Managed() && os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if expected != "" && digest(data) != expected {
		return nil, fs.ErrInvalid
	}
	return data, nil
}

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

func matches(site fs.FS, name, expected string) bool {
	f, err := site.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return err == nil && hex.EncodeToString(h.Sum(nil)) == expected
}

func (s *Site) managed(site fs.FS, marker, index []byte) *Generation {
	current := s.disk.Load()
	if current == nil || current.identity != string(marker) || !bytes.Equal(current.Index, index) {
		current = &Generation{Index: index, Entry: Entry(index), identity: string(marker)}
		if json.Unmarshal(marker, &current.proof) != nil || digest(index) != current.proof.Index || current.Entry == "" {
			return nil
		}
		s.disk.Store(current)
	}
	// The marker describes expected bytes. Even a warm lookup must prove the
	// live files still match, including a same-size edit with restored times.
	if current.proof.Manifest != "" && !matches(site, ".vite/manifest.json", current.proof.Manifest) {
		return nil
	}
	if !matches(site, strings.TrimPrefix(current.Entry, "/"), current.proof.Entry) {
		return nil
	}
	return current
}

// The publisher keeps this installation-level fact outside the exchanged
// directory. A missing directory must not change ownership on a cold start.
func (s *Site) managedInstall() bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(s.Dir), "."+filepath.Base(s.Dir)+"-managed"))
	return !os.IsNotExist(err)
}

// Current pins a single directory for verification and serving. Callers must
// close the returned generation after the last read.
func (s *Site) Current() (*Generation, bool) {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		if s.managedInstall() || !os.IsNotExist(err) {
			return nil, false
		}
		return s.embedded, s.embedded != nil
	}
	current, builtIn := s.selectCopy(root)
	if current == nil || builtIn {
		root.Close()
		return current, builtIn
	}
	// Only immutable metadata is cached. Each reader owns its own handle.
	pinned := *current
	pinned.root, pinned.Files = root, root.FS()
	return &pinned, false
}

func (s *Site) selectCopy(root *os.Root) (*Generation, bool) {
	site := root.FS()
	marker, err := root.ReadFile(GenerationFile)
	index, indexErr := root.ReadFile("index.html")
	if err == nil {
		if indexErr != nil {
			return nil, false
		}
		return s.managed(site, marker, index), false
	}
	if !os.IsNotExist(err) || s.managedInstall() {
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
	disk := &Generation{Index: index, Entry: Entry(index)}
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
		defer current.Close()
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
