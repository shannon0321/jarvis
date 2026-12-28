package folderaccess

import (
	"path/filepath"
	"strings"
)

// Discovery limits implicit macOS filesystem reads to the folder the caller
// selected. Listing a parent does not select its protected children.
type Discovery struct {
	home, physicalHome string
}

func NewDiscovery(home string) *Discovery {
	real, _ := filepath.EvalSymlinks(home)
	return &Discovery{home: foldedPath(home), physicalHome: foldedPath(real)}
}

func (d *Discovery) Allows(scope, path string) bool {
	target, selected := d.boundary(path), d.boundary(scope)
	return target == "" || target == selected || target == "library/" && strings.HasPrefix(selected, "library/")
}

// CanGitWalk reports whether git can enumerate a tree without crossing a
// protected folder. Git discovers untracked files before Persona sees them.
func (d *Discovery) CanGitWalk(scope string) bool {
	scope = foldedPath(scope)
	for _, home := range []string{d.home, d.physicalHome} {
		if home != "" && (containsPath(scope, home) || scope == home+"/library") {
			return false
		}
	}
	return !containsPath(scope, "/volumes")
}

func (d *Discovery) boundary(path string) string {
	path = foldedPath(path)
	if rel, ok := strings.CutPrefix(path, "/volumes/"); ok {
		volume, _, _ := strings.Cut(rel, "/")
		return "/volumes/" + volume
	}
	for _, home := range []string{d.home, d.physicalHome} {
		if home == "" {
			continue
		}
		rel, ok := strings.CutPrefix(path, home+"/")
		if !ok {
			continue
		}
		top, rest, _ := strings.Cut(rel, "/")
		switch top {
		case "desktop", "documents", "downloads", "music", "pictures", "movies", ".trash":
			return top
		case "library":
			child, _, _ := strings.Cut(rest, "/")
			return "library/" + child
		}
	}
	return ""
}

func foldedPath(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	return strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
}

func containsPath(root, path string) bool {
	return root == path || root != "" && strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}
