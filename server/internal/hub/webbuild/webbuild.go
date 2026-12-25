// Package webbuild is which copy of the web client a hub serves, and the build it is. A hub serves <data dir>/web
// (deploy.sh web swaps it in while the hub runs) unless the copy built into personad is newer; the build is named by
// the entry script its shell loads, exactly as the page names it (web/src/lib/web-shell.ts shellEntry): Vite names
// that file by its content's hash, so another build names another one.
//
// The hub says it on every API answer (Header), so an open page of another build hears of the new one on its next
// request, not at its next look at the shell (web/src/lib/new-version.ts). Old pages go on working meanwhile: their
// hashed assets stay where they were (publish_web.py keeps the two builds before the current one).
package webbuild

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// Site is the web client of one hub: the data dir's copy (Dir) and the one built in (Embedded, nil: none).
type Site struct {
	Dir      string
	embedded fs.FS
	builtIn  time.Time // when the built-in copy was built
	entry    string    // the built-in copy's build

	mu   sync.Mutex
	disk diskCopy
}

// diskCopy is what is known of the data dir's copy, read again only when its index.html changes (deploy.sh web swaps
// the whole directory in, so a new copy always brings a new index.html). A copy without a stamp, from a build before
// it, counts from its index.html's modification time: the build's, which tar keeps when deploy.sh web unpacks it.
type diskCopy struct {
	index time.Time
	size  int64
	built time.Time
	entry string
}

// New is the web client served from dir, or embedded where that is newer or dir has none.
func New(dir string, embedded fs.FS) *Site {
	s := &Site{Dir: dir}
	if embedded != nil {
		if st, err := fs.Stat(embedded, "index.html"); err == nil && !st.IsDir() {
			s.embedded, s.builtIn = embedded, BuiltAt(embedded)
			if b, err := fs.ReadFile(embedded, "index.html"); err == nil {
				s.entry = Entry(b)
			}
		}
	}
	return s
}

// Current is the copy to serve now and whether it is the built-in one; nil when there is neither. A newer built-in
// shell wins over the data dir's, while pages of the data dir's can still load its assets (the caller's choice).
func (s *Site) Current() (fs.FS, bool) {
	site, builtIn, _ := s.current()
	return site, builtIn
}

// Build is the build Current serves (its shell's Entry), "" when there is none.
func (s *Site) Build() string {
	_, _, build := s.current()
	return build
}

func (s *Site) current() (fs.FS, bool, string) {
	if st, err := os.Stat(filepath.Join(s.Dir, "index.html")); err == nil && !st.IsDir() {
		if disk := s.diskCopy(st); s.embedded == nil || !s.builtIn.After(disk.built) {
			return os.DirFS(s.Dir), false, disk.entry
		}
	}
	if s.embedded != nil {
		return s.embedded, true, s.entry
	}
	return nil, false, ""
}

func (s *Site) diskCopy(index os.FileInfo) diskCopy {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := &s.disk; !index.ModTime().Equal(d.index) || index.Size() != d.size {
		d.index, d.size = index.ModTime(), index.Size()
		d.built = BuiltAt(os.DirFS(s.Dir))
		if d.built.IsZero() {
			d.built = index.ModTime()
		}
		d.entry = ""
		if b, err := os.ReadFile(filepath.Join(s.Dir, "index.html")); err == nil {
			d.entry = Entry(b)
		}
	}
	return s.disk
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
