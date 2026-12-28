package node

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// gitPlace is where a working directory sits in git: the repository's main checkout (root), the working tree it is in
// (worktree: root itself, or a linked worktree's folder) and the branch checked out there ("" when detached). The apps
// list machine → project (root) → worktree (labelled branch) → sessions with it (#1805).
type gitPlace struct{ root, worktree, branch string }

// fillGitPlace sets s's RepoRoot (unless its host already named it: Paseo, a Codex project), Worktree and Branch from
// its working directory. Both paths are physical directories (physicalGitPlace), whichever way s names its own, and
// so is the root a host named: a host that writes it through a link would have its main checkout a linked worktree
// of itself (physicalDirs). The assistant's own conversations are not in a project.
func fillGitPlace(s *proto.Session) {
	updateGitPlace(s, gitPlaces.lookup, physicalDirs.lookup)
}

func updateGitPlace(s *proto.Session, lookup, physical func(string) gitPlace) {
	if s.Cwd == "" || s.Assistant {
		return
	}
	if filepath.IsAbs(s.RepoRoot) {
		if real := physical(s.RepoRoot).root; real != "" {
			s.RepoRoot = real
		}
	}
	p := lookup(s.Cwd)
	if p.worktree == "" {
		return
	}
	if s.RepoRoot == "" {
		s.RepoRoot = p.root
	}
	if s.Worktree == "" {
		s.Worktree = p.worktree
	}
	if s.Branch == "" {
		s.Branch = p.branch
	}
}

type gitMetadata struct {
	real func(string) string
	stat func(string) (os.FileInfo, error)
	read func(string) ([]byte, error)
}

func localGitMetadata() gitMetadata {
	return gitMetadata{real: realPath, stat: os.Stat, read: os.ReadFile}
}

func (n *Node) discoveryGitMetadata(scope string) gitMetadata {
	return resolvedGitMetadata(func(path string) (string, error) {
		return n.fileService().DiscoveryPath(scope, path)
	})
}

func resolvedGitMetadata(resolve func(string) (string, error)) gitMetadata {
	return gitMetadata{
		real: func(path string) string {
			if real, err := resolve(path); err == nil {
				return real
			}
			return ""
		},
		stat: func(path string) (os.FileInfo, error) {
			real, err := resolve(path)
			if err != nil {
				return nil, err
			}
			return os.Stat(real)
		},
		read: func(path string) ([]byte, error) {
			real, err := resolve(path)
			if err != nil {
				return nil, err
			}
			return os.ReadFile(real)
		},
	}
}

func (n *Node) fillDiscoveredGitPlace(s *proto.Session, scope string) {
	if n.discovery == nil {
		fillGitPlace(s)
		return
	}
	metadata := n.discoveryGitMetadata(scope)
	updateGitPlace(s, func(cwd string) gitPlace {
		return n.lookupGitMetadata(gitPlaces, cwd, scope, metadata.physicalGitPlace)
	}, func(dir string) gitPlace {
		return n.lookupGitMetadata(physicalDirs, dir, scope, func(path string) gitPlace { return gitPlace{root: metadata.real(path)} })
	})
}

func (n *Node) lookupGitMetadata(cache *gitPlaceCache, path, scope string, read func(string) gitPlace) gitPlace {
	if !n.discovery.Allows(scope, path) {
		read = nil
	}
	return cache.lookupWith(path, read)
}

type gitCheckout struct {
	worktree, gitDir, commonDir string
}

// checkout finds the .git nearest above cwd and follows the metadata layout
// without running Git. A linked checkout can keep per-worktree and shared metadata
// in separate directories.
func (g gitMetadata) checkout(cwd string) gitCheckout {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return gitCheckout{}
	}
	for dir := filepath.Clean(cwd); ; {
		dotGit := filepath.Join(dir, ".git")
		if st, err := g.stat(dotGit); err == nil {
			switch {
			case st.IsDir():
				return gitCheckout{worktree: dir, gitDir: dotGit}
			case st.Mode().IsRegular():
				gitDir := g.pointedGitDir(dotGit, dir)
				if gitDir == "" {
					return gitCheckout{}
				}
				return gitCheckout{worktree: dir, gitDir: gitDir, commonDir: g.commonDir(gitDir)}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return gitCheckout{}
		}
		dir = parent
	}
}

func (g gitMetadata) readGitPlace(cwd string) gitPlace {
	checkout := g.checkout(cwd)
	if checkout.gitDir == "" {
		return gitPlace{}
	}
	root := checkout.worktree
	if checkout.commonDir != "" {
		root = g.mainCheckout(checkout.commonDir)
	}
	return gitPlace{root: root, worktree: checkout.worktree, branch: g.headBranch(checkout.gitDir)}
}

// physicalGitPlace is the Git place of the physical directory cwd is (symbolic links resolved, realPath), with the
// project and the working tree named by their physical directories too. The records the sessions of one repository
// come from do not agree on how to write a directory that is reached through a link (a home on another mount, macOS's
// /tmp): Claude Code records the physical one, Codex the one it was started in, and a host that names the project
// (Paseo, a Codex project) what git says, the physical one again. Read as written, one repository became two
// projects, and a host's main checkout a linked worktree of itself (#4492). The directory is resolved before the
// walk up, as git resolves the one it runs in: a link into a repository (~/.config/nvim → ~/dotfiles/nvim) is in that
// repository, and a link that leads out of one is not in it. The project and the working tree are resolved after
// it, because a linked worktree's .git file still writes its git dir the way `git worktree add` was run. A session's
// own cwd stays as its record has it; workspace_cwd is its physical directory.
func physicalGitPlace(cwd string) gitPlace {
	return localGitMetadata().physicalGitPlace(cwd)
}

func (g gitMetadata) physicalGitPlace(cwd string) gitPlace {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return gitPlace{}
	}
	p := g.readGitPlace(g.real(filepath.Clean(cwd)))
	if p.worktree == "" {
		return p
	}
	main := p.worktree == p.root
	p.root = g.real(p.root)
	if main {
		p.worktree = p.root
	} else {
		p.worktree = g.real(p.worktree)
	}
	return p
}

// pointedGitDir reads a .git file ("gitdir: <path>", relative to the folder it is in).
func (g gitMetadata) pointedGitDir(file, dir string) string {
	b, err := g.read(file)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	path, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	if path = strings.TrimSpace(path); !ok || path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return filepath.Clean(path)
}

// commonDir is a linked worktree's shared git dir (its "commondir" file, relative to gitDir); "" for a submodule or a
// main checkout, which have none.
func (g gitMetadata) commonDir(gitDir string) string {
	b, err := g.read(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return ""
	}
	path := strings.TrimSpace(string(b))
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(gitDir, path)
	}
	return filepath.Clean(path)
}

// mainCheckout is the working tree a linked worktree's shared git dir belongs to: the folder holding a ".git" dir, a
// submodule's checkout (git keeps a submodule's git dir under the parent's .git/modules and names its checkout in
// core.worktree), else the bare repository itself, which has no checkout of its own.
func (g gitMetadata) mainCheckout(common string) string {
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	if tree := g.coreWorktree(common); tree != "" {
		return tree
	}
	return common
}

// coreWorktree is core.worktree from a git dir's config, relative to that git dir; "" when unset or unreadable.
func (g gitMetadata) coreWorktree(gitDir string) string {
	b, err := g.read(filepath.Join(gitDir, "config"))
	if err != nil {
		return ""
	}
	core := false
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			core = strings.EqualFold(strings.TrimSpace(strings.Trim(line, "[]")), "core")
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !core || !ok || !strings.EqualFold(strings.TrimSpace(key), "worktree") {
			continue
		}
		path := strings.Trim(strings.TrimSpace(value), `"`)
		if path == "" {
			return ""
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(gitDir, path)
		}
		return filepath.Clean(path)
	}
	return ""
}

// headBranch is the branch HEAD names ("ref: refs/heads/<branch>"); "" when detached or unreadable.
func (g gitMetadata) headBranch(gitDir string) string {
	b, err := g.read(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	ref, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "ref:")
	if !ok {
		return ""
	}
	branch, _ := strings.CutPrefix(strings.TrimSpace(ref), "refs/heads/")
	return branch
}
