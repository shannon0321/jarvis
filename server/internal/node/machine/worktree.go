package machine

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// "New worktree…": a Git worktree of a workspace's repository, opened as a workspace of
// the terminal host. The host does it when it can (herdr: `worktree create`, which groups the checkout under the
// repository's workspace); a host that cannot gets `git worktree add` and a plain new workspace. The hub lets only a
// full device call it. The request names a workspace the host lists, a branch and a path; the checkout is never forced
// (a branch checked out elsewhere, a path git refuses, a directory with something in it are all refusals) and nothing
// is deleted.

// maxBranch bounds a branch name (git's own limit on a ref name is far above anything typed).
const maxBranch = 255

// CanWorktree: the host can make worktrees: its own way, or herdr's fallback (git, then a new workspace).
func CanWorktree(h host.Host) bool {
	if w, ok := h.(host.Worktreer); ok && w.CanWorktree() {
		return true
	}
	_, launcher := h.(host.Launcher)
	return launcher && h.Kind() == host.Herdr
}

// worktreeUnsupported: the engine of kind has no checkouts. The code survives the wire, where errors.Is does not, so
// the hub can tell "cannot" from a failure (an inferred task then runs in its own directory).
func worktreeUnsupported(kind string) error {
	return host.Mark(&rpc.Error{Code: proto.CodeWorktreeUnsupported, Message: fmt.Sprintf("%v: %s cannot do this", host.ErrUnsupported, kind)},
		host.ErrUnsupported)
}

// worktreeRepo is the repository a workspace is in.
type worktreeRepo struct {
	root, name, branch string
	mainRoot           string // the main checkout when root is a linked worktree
}

// repoOfWorkspace finds the repository of a workspace the host lists, and the host that makes its worktrees. Without
// a workspace, cwd names the repository. Its deepest holding space is used only when its matched directory is inside
// that repository; an ancestor space can belong to a different repository. It returns the workspace it used.
func (n *Service) repoOfWorkspace(ctx context.Context, kind, workspace, cwd string) (host.Host, string, worktreeRepo, error) {
	var repo worktreeRepo
	if workspace == "" && cwd == "" {
		return nil, "", repo, errors.New("workspace_id is required")
	}

	if !slices.Contains(host.Kinds, kind) {
		kind = host.Herdr
	}
	h, err := n.worktrees.Hosts.Host(kind)
	if err != nil {
		return nil, "", repo, err
	}
	if !CanWorktree(h) {
		return nil, "", repo, worktreeUnsupported(h.Kind())
	}
	if workspace == "" {
		dir := proto.ExpandHome(cwd, n.home)
		space, err := n.holdingDirectory(ctx, h, dir)
		if err != nil && !errors.Is(err, ErrNoHoldingSpace) {
			return nil, "", repo, err
		}
		// The requested Git directory is authoritative, even when no terminal space holds it.
		// Only a matched directory within that repository may supply a workspace ID.
		dir, err = n.worktrees.Hosts.GitPath(dir)
		if err != nil {
			return nil, "", repo, err
		}
		repo, err = n.repoAt(ctx, dir)
		if err == nil && space.Workspace != "" && within(space.Cwd, pathutil.Real(repo.root)) {
			workspace = space.Workspace
		}
		return h, workspace, repo, err
	}
	dir, err := n.worktrees.Hosts.WorkspacePath(ctx, workspace, kind)
	if err != nil {
		return nil, "", repo, err
	}
	dir, err = n.worktrees.Hosts.GitPath(dir)
	if err != nil {
		return nil, "", repo, errors.New("不知道这个工作区的目录")
	}
	if repo, err = n.repoAt(ctx, dir); err != nil {
		return nil, "", repo, err
	}
	return h, workspace, repo, nil
}

// requireCommit refuses a repository nobody has committed to: no ref names a commit (an unborn HEAD and nothing
// fetched), so a new worktree has no base (git: "invalid reference: main") and would hold none of the folder's files
// anyway. The code lets the hub run an inferred task in the folder itself instead (#5548). A repository with commits on
// some ref passes even when HEAD is an orphan branch, and a git that cannot answer is its own error, never "no commits".
func (n *Service) requireCommit(ctx context.Context, repo worktreeRepo) error {
	out, err := n.git(ctx, repo.root, "rev-list", "-n", "1", "--all")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "" {
		return nil
	}
	return &rpc.Error{Code: proto.CodeWorktreeNoCommits,
		Message: i18n.T(i18n.From(ctx), "worktree-composer.no_commits", i18n.Args{"path": repo.root})}
}

// repoAt is the repository dir is in: its root, the branch checked out there and its name (a linked worktree is named
// for its repository).
func (n *Service) repoAt(ctx context.Context, dir string) (worktreeRepo, error) {
	var repo worktreeRepo
	root, err := n.git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSpace(root) == "" {
		return repo, errors.New("这个工作区不在 Git 仓库里")
	}
	repo.root = strings.TrimSpace(root)
	// "" on a detached HEAD
	if b, err := n.git(ctx, repo.root, "branch", "--show-current"); err == nil {
		repo.branch = strings.TrimSpace(b)
	}
	repo.name = filepath.Base(repo.root)
	// Not --path-format=absolute: git before 2.31 echoes that option back as a line of output instead of failing
	// (#3442). --git-common-dir is relative to the directory it ran in unless it is absolute.
	if common, err := n.git(ctx, repo.root, "rev-parse", "--git-common-dir"); err == nil && strings.TrimSpace(common) != "" {
		c := strings.TrimSpace(common)
		if !filepath.IsAbs(c) {
			c = filepath.Join(repo.root, c)
		}
		if c = filepath.Clean(c); filepath.Base(c) == ".git" {
			mainRoot := filepath.Dir(c)
			repo.name = filepath.Base(mainRoot) // a linked worktree is named for its repository
			if mainRoot != filepath.Clean(repo.root) {
				repo.mainRoot = mainRoot
			}
		} else if c != filepath.Clean(repo.root) {
			repo.name = strings.TrimSuffix(filepath.Base(c), ".git") // a bare repository
		}
	}
	return repo, nil
}

// worktreesDir is where the host puts the checkouts of a repository: `<its worktrees directory>/<repo>`.
func (n *Service) worktreesDir(h host.Host, repo string) string {
	base := filepath.Join(n.home, ".herdr", "worktrees")
	if w, ok := h.(host.Worktreer); ok {
		base = w.WorktreesDir(n.home)
	}
	return filepath.Join(base, repo)
}

// PrepareWorktree is what the dialog starts from: the repository, the branch the workspace is on, and the directory
// checkouts of this repository go under.
func (n *Service) PrepareWorktree(ctx context.Context, kind, workspace, cwd string) (proto.WorktreePrepare, error) {
	h, _, repo, err := n.repoOfWorkspace(ctx, kind, workspace, cwd)
	if err != nil {
		return proto.WorktreePrepare{}, err
	}
	if err = n.requireCommit(ctx, repo); err != nil {
		return proto.WorktreePrepare{}, err
	}
	return proto.WorktreePrepare{Root: repo.root, RepoName: repo.name, Branch: repo.branch, Path: n.worktreesDir(h, repo.name),
		AutomaticName: true}, nil
}

// checkBranch accepts a branch name git takes (new or existing), and nothing that git would read as an option or a
// revision expression.
func (n *Service) checkBranch(ctx context.Context, root, branch string) error {
	if branch == "" {
		return errors.New("分支名不能为空")
	}
	if len(branch) > maxBranch || strings.HasPrefix(branch, "-") {
		return errors.New("分支名不合法")
	}
	if out, err := n.git(ctx, root, "check-ref-format", "--branch", branch); err != nil || strings.TrimSpace(out) != branch {
		return errors.New("分支名不合法")
	}
	return nil
}

// checkoutPath turns what was typed into the absolute path of the checkout, and refuses one that already holds
// something (an empty directory is fine: git fills it; anything else is CodeWorktreePathTaken, in the request's
// language) or lies inside the repository's own git directory.
func (n *Service) checkoutPath(ctx context.Context, root, typed string) (string, error) {
	p := strings.TrimSpace(typed)
	if p == "" {
		return "", errors.New("检出路径不能为空")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = filepath.Join(n.home, p[1:])
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("检出路径要写完整路径")
	}
	p = filepath.Clean(p)
	// Compared as real paths: git gives the root with its symlinks resolved (macOS's /var is /private/var), so a
	// path typed through a link would pass a check of the spelling alone (#2650).
	if within(pathutil.Real(p), pathutil.Real(filepath.Join(root, ".git"))) {
		return "", errors.New("检出路径不能放在 .git 里面")
	}
	switch fi, err := os.Stat(p); {
	case err == nil && !fi.IsDir():
		return "", errors.New("检出路径已经是一个文件")
	case err == nil:
		if entries, err := os.ReadDir(p); err != nil || len(entries) > 0 {
			return "", pathTakenError(ctx, p)
		}
	case !errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("读不了检出路径：%w", err)
	}
	return p, nil
}

// pathTakenError is checkoutPath's refusal of a checkout path that holds something: coded, so the hub can say what to
// do next (the path's own checkout may be the task's to reuse), and never adopted here.
func pathTakenError(ctx context.Context, p string) error {
	data, _ := json.Marshal(map[string]string{"path": p})
	return &rpc.Error{Code: proto.CodeWorktreePathTaken, Data: data,
		Message: i18n.T(i18n.From(ctx), "worktree-composer.path_taken", i18n.Args{"path": p})}
}

// within: p is dir or lies under it (both clean).
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

// CreateWorktree makes the checkout and, unless openWorkspace is false for a herdr task, opens it as a workspace of the host.
func (n *Service) CreateWorktree(ctx context.Context, kind, workspace, cwd, branch, path string, openWorkspace *bool) (proto.WorktreeCreateResult, error) {
	var res proto.WorktreeCreateResult
	branch = strings.TrimSpace(branch)
	h, workspace, repo, err := n.repoOfWorkspace(ctx, kind, workspace, cwd)
	if err != nil {
		return res, err
	}
	if err = n.requireCommit(ctx, repo); err != nil {
		return res, err
	}
	if err := n.checkBranch(ctx, repo.root, branch); err != nil {
		return res, err
	}
	dest, err := n.checkoutPath(ctx, repo.root, path)
	if err != nil {
		return res, err
	}
	var created *host.Created
	checkoutOnly := openWorkspace != nil && !*openWorkspace
	if checkoutOnly {
		if !n.worktrees.Hosts.SupportsCheckoutOnly(h) {
			return res, errors.New("open_workspace=false is supported only on herdr")
		}
		// Older herdr versions have no checkout-only RPC. Use the node's existing Git fallback for every
		// source workspace, then open the Agent's tab in the task workspace instead of opening a new one.
		created, err = n.worktreeByGit(ctx, h, repo, branch, dest, false)
	} else if w, ok := h.(host.Worktreer); ok && w.CanWorktree() {
		if main, ok := h.(interface {
			CreateWorktreeFromMain(context.Context, string, string, string, string, string) (*host.Created, error)
		}); ok && repo.mainRoot != "" {
			base := ""
			if !n.branchExists(ctx, repo.root, branch) {
				var baseErr error
				base, baseErr = n.git(ctx, repo.root, "rev-parse", "HEAD")
				if baseErr != nil {
					return res, baseErr
				}
				base = strings.TrimSpace(base)
			}
			created, err = main.CreateWorktreeFromMain(ctx, workspace, repo.mainRoot, base, branch, dest)
		} else if workspace != "" {
			created, err = w.CreateWorktree(ctx, workspace, branch, dest)
		} else if fromCwd, ok := h.(interface {
			CreateWorktreeFromCwd(context.Context, string, string, string) (*host.Created, error)
		}); ok {
			// No workspace holds the repository (none open, or one whose tabs are in different folders): herdr still
			// makes it from the repository's own folder, so the workspace carries its repository and sits under it in
			// the sidebar. worktreeByGit's plain workspace carried neither, only the repository's name as its label.
			created, err = fromCwd.CreateWorktreeFromCwd(ctx, repo.root, branch, dest)
		} else {
			created, err = n.worktreeByGit(ctx, h, repo, branch, dest)
		}
	} else {
		created, err = n.worktreeByGit(ctx, h, repo, branch, dest)
	}
	if err != nil {
		return res, errors.New(GitFailure(err)) // the dialog says "Couldn't create the worktree" before it
	}
	// A host that ran git on this computer wrote the links under the home's real path; nothing to do when the host's
	// git (herdr's, in its own environment) or worktreeByGit already wrote the home's spelling (worktree_links.go).
	n.MakeWorktreeLinksPortable(cmp.Or(created.Path, dest))
	if !checkoutOnly {
		n.worktrees.Hosts.WorkspaceOpened(ctx, h, created)
	}
	res = proto.WorktreeCreateResult{WorkspaceID: created.SpaceID, TabID: created.SlotID, Path: dest, Branch: branch}
	if created.Path != "" {
		res.Path = created.Path
	}
	if created.Branch != "" {
		res.Branch = created.Branch
	}
	if created.Pane.ID != "" {
		res.Pane = created.Pane.String()
		res.Terminal = "pane:" + res.Pane
	}
	return res, nil
}

// CreateAutomaticWorktree makes a worktree with a name of the node's choosing: an unused agent branch and its folder in
// the host's checkouts directory. Explicit names go through CreateWorktree with all its branch/path checks, as these do.
func (n *Service) CreateAutomaticWorktree(ctx context.Context, kind, workspace, cwd string) (proto.WorktreeCreateResult, error) {
	h, workspace, repo, err := n.repoOfWorkspace(ctx, kind, workspace, cwd)
	if err != nil {
		return proto.WorktreeCreateResult{}, err
	}
	for range 8 {
		var seed [8]byte
		if _, err := rand.Read(seed[:]); err != nil {
			return proto.WorktreeCreateResult{}, err
		}
		branch := agentBranchPrefix + "worktree-" + hex.EncodeToString(seed[:])
		path := filepath.Join(n.worktreesDir(h, repo.name), strings.ReplaceAll(branch, "/", "-"))
		if n.branchExists(ctx, repo.root, branch) || pathTaken(path) {
			continue
		}
		return n.CreateWorktree(ctx, kind, workspace, cwd, branch, path, nil)
	}
	return proto.WorktreeCreateResult{}, errors.New("Could not find an unused worktree name")
}

// worktreeByGit is the way for a host that makes no worktrees itself: git adds the checkout (an existing local branch
// as it is, else a new branch from the repository's HEAD; no --force), then the host opens a workspace in it unless
// this is a herdr task checkout. When the workspace cannot be opened the checkout stays, and the error says so.
func (n *Service) worktreeByGit(ctx context.Context, h host.Host, repo worktreeRepo, branch, dest string, open ...bool) (*host.Created, error) {
	l, ok := h.(host.Launcher)
	if !ok {
		return nil, fmt.Errorf("%w: %s cannot do this", host.ErrUnsupported, h.Kind())
	}
	args := []string{"worktree", "add", "-b", branch, "--", dest}
	if _, err := n.git(ctx, repo.root, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		args = []string{"worktree", "add", "--", dest, branch}
	}
	if err := n.addWorktree(ctx, repo.root, dest, args...); err != nil {
		return nil, err
	}
	if len(open) > 0 && !open[0] {
		return &host.Created{Path: dest, Branch: branch}, nil
	}
	c, err := l.CreateSpace(ctx, dest, repo.name)
	if err != nil {
		return nil, fmt.Errorf("检出已创建，但没能打开工作区：%w", err)
	}
	return c, nil
}

// GitFailure is the line git gave as the reason ("fatal: …"), after an earlier line that names the cause when there
// is one (gitCause), else the error as it is; one short line for a toast.
func GitFailure(err error) string {
	msg := err.Error()
	lines := strings.Split(msg, "\n")
	for i, line := range lines {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "fatal: "); ok {
			if cause := gitCause(lines[:i]); cause != "" && !strings.Contains(rest, cause) {
				return clipGitError(cause + "; " + rest)
			}
			return clipGitError(rest)
		}
	}
	return clipGitError(msg)
}

// gitCause is what lines (git's output before its fatal line) say of why git stopped: a program the shell could not
// run (bash and zsh say "command not found", dash "not found"), else the last "error: …" line; "" for neither. A filter
// git-lfs installs fails as "git-lfs filter-process: git-lfs: command not found", and what git says after it ("the
// remote end hung up unexpectedly", "a.bin: smudge filter lfs failed") does not name git-lfs (#10127).
func gitCause(lines []string) string {
	cause := ""
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "command not found") || strings.HasSuffix(line, ": not found") {
			return line
		}
		if rest, ok := strings.CutPrefix(line, "error: "); ok {
			cause = rest
		}
	}
	return cause
}
