package knowledge

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	checkoutsFileName = "checkouts.json"
	maxCheckoutDepth  = 6
	checkoutCacheTTL  = time.Minute
)

// checkoutsConfig is the schema of ~/.persona/knowledge/checkouts.json. It lives beside store.json,
// never inside it, so older builds that reject unknown fields in store.json keep opening the store.
type checkoutsConfig struct {
	Roots []string `json:"roots"`
}

type rawCheckout struct {
	Dir    string
	Remote string
}

type codeCheckout struct {
	RepoID string // e.g. "repo:persona"
	Name   string // short display name, e.g. "persona"
	Dir    string
	Remote string
}

type checkoutCache struct {
	modTime  time.Time
	size     int64
	loadedAt time.Time
	items    []rawCheckout
}

var skipCheckoutDirs = map[string]bool{
	".git":         true,
	".cache":       true,
	".herdr":       true,
	".local":       true,
	".ruff_cache":  true,
	".tmp":         true,
	".worktrees":   true,
	"build":        true,
	"dist":         true,
	"go":           true,
	"node_modules": true,
	"target":       true,
	"vendor":       true,
	"worktrees":    true,
}

func (e *Engine) loadRawCheckouts(fresh bool) []rawCheckout {
	cfgPath := filepath.Join(e.state, checkoutsFileName)
	info, err := os.Stat(cfgPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	now := e.now()
	if !fresh {
		e.checkoutMu.Lock()
		cached := e.checkouts
		e.checkoutMu.Unlock()
		if !cached.loadedAt.IsZero() && cached.modTime.Equal(info.ModTime()) && cached.size == info.Size() &&
			now.Sub(cached.loadedAt) < checkoutCacheTTL {
			return cached.items
		}
	}
	items := discoverCheckouts(readCheckoutRoots(cfgPath))
	e.checkoutMu.Lock()
	e.checkouts = checkoutCache{modTime: info.ModTime(), size: info.Size(), loadedAt: now, items: items}
	e.checkoutMu.Unlock()
	return items
}

func readCheckoutRoots(cfgPath string) []string {
	f, err := os.Open(cfgPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	var cfg checkoutsConfig
	if json.NewDecoder(io.LimitReader(f, 32<<10)).Decode(&cfg) != nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	var roots []string
	for _, root := range cfg.Roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		if root == "~" && home != "" {
			root = home
		} else if strings.HasPrefix(root, "~/") && home != "" {
			root = filepath.Join(home, root[2:])
		}
		if !filepath.IsAbs(root) {
			continue
		}
		root = filepath.Clean(root)
		if st, err := os.Stat(root); err == nil && st.IsDir() && !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	return roots
}

func discoverCheckouts(roots []string) []rawCheckout {
	if len(roots) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var found []rawCheckout
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			if dir != root {
				if skipCheckoutDirs[d.Name()] {
					return fs.SkipDir
				}
				if rel, err := filepath.Rel(root, dir); err == nil && strings.Count(rel, string(filepath.Separator))+1 > maxCheckoutDepth {
					return fs.SkipDir
				}
			}
			gitDir := filepath.Join(dir, ".git")
			if st, err := os.Lstat(gitDir); err == nil && st.IsDir() {
				if !seen[dir] {
					seen[dir] = true
					if remote := canonRemoteURL(readGitOriginURL(gitDir)); remote != "" {
						found = append(found, rawCheckout{Dir: dir, Remote: remote})
					}
				}
				return fs.SkipDir
			}
			return nil
		})
	}
	slices.SortFunc(found, func(a, b rawCheckout) int {
		if len(a.Dir) != len(b.Dir) {
			return len(a.Dir) - len(b.Dir)
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	return found
}

// readGitOriginURL reads [remote "origin"] url directly from .git/config without spawning git.
func readGitOriginURL(gitDir string) string {
	f, err := os.Open(filepath.Join(gitDir, "config"))
	if err != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, 256<<10))
	inOrigin := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			inOrigin = strings.EqualFold(line, `[remote "origin"]`)
			continue
		}
		if !inOrigin {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "url") {
			v = strings.TrimSpace(v)
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// canonRemoteURL turns a Git remote URL into a lower-case host/owner/name form for matching against
// repository page aliases. Bare filesystem paths return "".
func canonRemoteURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" || strings.HasPrefix(u, "/") {
		return ""
	}
	if i := strings.Index(u, "://"); i > 0 {
		u = u[i+3:]
	}
	if at := strings.IndexByte(u, '@'); at >= 0 {
		slash := strings.IndexByte(u, '/')
		if slash < 0 || at < slash {
			u = u[at+1:]
		}
	}
	first, _, _ := strings.Cut(u, "/")
	if host, rest, ok := strings.Cut(u, ":"); ok && strings.ContainsRune(first, ':') {
		// Strip optional numeric port prefix in host:port/path.
		if slash := strings.IndexByte(rest, '/'); slash > 0 && allDigits(rest[:slash]) {
			rest = rest[slash+1:]
		}
		u = host + "/" + strings.TrimLeft(rest, "/")
	}
	u = strings.Trim(u, "/")
	u = strings.TrimSuffix(u, ".git")
	return strings.ToLower(u)
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func normRepoName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if r == '-' || r == '_' || r == ' ' || r == '.' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// matchCheckouts binds discovered Git checkouts unambiguously to current repo:* pages by remote URL
// against repository page stems, titles and aliases.
func matchCheckouts(pages []Page, raw []rawCheckout) map[string]codeCheckout {
	if len(raw) == 0 {
		return nil
	}
	exact := map[string]map[string]bool{}
	folded := map[string]map[string]bool{}
	add := func(m map[string]map[string]bool, key, id string) {
		if key == "" {
			return
		}
		if m[key] == nil {
			m[key] = map[string]bool{}
		}
		m[key][id] = true
	}
	for _, p := range pages {
		m := p.Metadata
		if m.EntityType != "repo" || m.Status != "current" || m.EntityID == "" {
			continue
		}
		stem := pageName(p.Path)
		candidates := append([]string{stem, strings.TrimSuffix(stem, "_repo"), strings.TrimPrefix(m.EntityID, "repo:"), m.Title}, m.Aliases...)
		for _, name := range candidates {
			name = strings.ToLower(strings.TrimSpace(name))
			if name == "" {
				continue
			}
			add(exact, name, m.EntityID)
			add(folded, normRepoName(name), m.EntityID)
		}
	}
	out := map[string]codeCheckout{}
	for _, co := range raw {
		parts := strings.Split(co.Remote, "/")
		base := parts[len(parts)-1]
		tiers := []map[string]bool{exact[co.Remote]}
		if len(parts) > 1 {
			tiers = append(tiers, exact[strings.Join(parts[1:], "/")])
		}
		tiers = append(tiers, exact[base], folded[normRepoName(base)])
		var chosen map[string]bool
		for _, tier := range tiers {
			if len(tier) > 0 {
				chosen = tier
				break
			}
		}
		if len(chosen) != 1 {
			continue
		}
		for id := range chosen {
			if _, exists := out[id]; !exists {
				out[id] = codeCheckout{RepoID: id, Name: strings.TrimPrefix(id, "repo:"), Dir: co.Dir, Remote: co.Remote}
			}
		}
	}
	return out
}
