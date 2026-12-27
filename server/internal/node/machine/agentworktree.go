package machine

// A new agent in a Git worktree of its own (#6115): worktree.add makes one
// of the repository a folder is in, under the directory the computer already puts this repository's checkouts in (#2431,
// worktreesDir), on a branch of its own (persona/<the agent's name>), and opens nothing: the agent's start opens its
// workspace. worktree.status tells whether a folder is such a worktree and what removing it would lose; worktree.remove
// takes one of them away when the agent is closed and the user says so. Nothing is forced unless the user confirmed it
// (force): uncommitted changes, or a branch with commits the main checkout's branch lacks, are refusals first.

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/gitworktree"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// agentBranchPrefix is the branch prefix of a new agent's worktree.
const agentBranchPrefix = "persona/"

// maxSlug bounds the part of a branch taken from the agent's name.
const maxSlug = 40

// agentBranch is the branch a new agent's worktree gets from its name: persona/<slug>, "agent" when the name has no
// ASCII letters or digits.
func agentBranch(nameHint string) string {
	slug := gitworktree.WorktreeSlug(nameHint)
	if len(slug) > maxSlug {
		slug = strings.TrimRight(slug[:maxSlug], "-")
	}
	if slug == "" {
		slug = "agent"
	}
	return agentBranchPrefix + slug
}

// AddAgentWorktree makes a worktree of the repository cwd is in, for a new agent. An empty branch is the agent's own
// (agentBranch, made unique: -2, -3… while the branch or its folder is taken); a branch given is used as it is: an
// existing one checked out, a new one made from the repository's HEAD.
func (n *Service) AddAgentWorktree(ctx context.Context, kind, cwd, branch, nameHint string) (proto.WorktreeAdded, error) {
	var res proto.WorktreeAdded
	dir := proto.ExpandHome(strings.TrimSpace(cwd), n.home)
	if dir == "" || !filepath.IsAbs(dir) {
		return res, operationRefusal("not_a_repository", "the folder is not in a Git repository", nil)
	}
	repo, err := n.repoAt(ctx, dir)
	if err != nil {
		return res, operationRefusal("not_a_repository", "the folder is not in a Git repository", nil)
	}
	h, _ := n.worktrees.Hosts.Host(kind) // the host's checkouts directory; without one, herdr's
	base := n.worktreesDir(h, repo.name)
	branch = strings.TrimSpace(branch)
	candidates := []string{branch}
	if branch == "" {
		own := agentBranch(nameHint)
		candidates = []string{own}
		for i := 2; i <= 50; i++ {
			candidates = append(candidates, own+"-"+strconv.Itoa(i))
		}
	}
	for _, b := range candidates {
		dest := filepath.Join(base, gitworktree.WorktreeDirName(b))
		exists := n.branchExists(ctx, repo.root, b)
		if len(candidates) > 1 && (exists || pathTaken(dest)) {
			continue // the agent's own name is taken: the next
		}
		if err := n.checkBranch(ctx, repo.root, b); err != nil {
			return res, err
		}
		if dest, err = n.checkoutPath(ctx, repo.root, dest); err != nil {
			return res, err
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return res, err
		}
		args := []string{"worktree", "add", "-b", b, "--", dest}
		if exists {
			args = []string{"worktree", "add", "--", dest, b}
		}
		if err := n.addWorktree(ctx, repo.root, dest, args...); err != nil {
			return res, operationRefusal("worktree_failed", GitFailure(err), nil)
		}
		return proto.WorktreeAdded{Path: dest, Branch: b, Root: repo.root}, nil
	}
	return res, noAgentBranch(ctx)
}

// noAgentBranch is the refusal when the agent's own branch name and the next 49 are all taken.
func noAgentBranch(ctx context.Context) error {
	return operationRefusal("worktree_failed", i18n.T(i18n.From(ctx), "worktree-composer.agent_branch_exhausted"), nil)
}

func (n *Service) branchExists(ctx context.Context, root, branch string) bool {
	_, err := n.git(ctx, root, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// pathTaken: something is there (an empty directory is not something).
func pathTaken(p string) bool {
	entries, err := os.ReadDir(p)
	if err != nil {
		_, statErr := os.Stat(p)
		return statErr == nil // a file
	}
	return len(entries) > 0
}

// WorktreeStatus says what cwd is: a linked worktree or not, Persona's or not, and what removing it would lose; and,
// for any folder in a repository, where worktree.add would put a new agent's worktree. A folder outside any repository
// is simply not a worktree. A missing or non-directory path returns CodeNoFolder rather than being swallowed.
func (n *Service) WorktreeStatus(ctx context.Context, kind, cwd string) (proto.WorktreeStatus, error) {
	var st proto.WorktreeStatus
	dir := proto.ExpandHome(strings.TrimSpace(cwd), n.home)
	if dir == "" {
		return st, nil
	}
	if !filepath.IsAbs(dir) {
		return st, missingFolderError(ctx, dir)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return st, missingFolderError(ctx, dir)
		}
		return st, err
	}
	if !fi.IsDir() {
		return st, missingFolderError(ctx, dir)
	}
	top, err := n.git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSpace(top) == "" {
		return st, nil
	}
	st.Path = strings.TrimSpace(top)
	repo, err := n.repoAt(ctx, st.Path)
	if err != nil {
		return st, nil
	}
	st.Branch = repo.branch
	h, _ := n.worktrees.Hosts.Host(kind)
	st.Checkouts = n.worktreesDir(h, repo.name)
	gitDir, err1 := n.absGit(ctx, st.Path, "--git-dir")
	common, err2 := n.absGit(ctx, st.Path, "--git-common-dir")
	if err1 != nil || err2 != nil || gitDir == common {
		return st, nil // the main checkout, not a linked worktree
	}
	st.Worktree = true
	st.Ours = within(pathutil.Real(st.Path), pathutil.Real(st.Checkouts))
	out, err := n.git(ctx, st.Path, "status", "--porcelain")
	st.Dirty = gitworktree.CountPorcelainDirty(out, err)
	if out, err := n.git(ctx, st.Path, "worktree", "list", "--porcelain"); err == nil {
		st.Root = gitworktree.MainWorktreeRoot(out)
	}
	if st.Root != "" {
		if b, err := n.git(ctx, st.Root, "branch", "--show-current"); err == nil {
			st.MainBranch = strings.TrimSpace(b)
		}
	}
	if st.Branch != "" && st.MainBranch != "" && st.Branch != st.MainBranch {
		out, err := n.git(ctx, st.Path, "rev-list", "--count", st.MainBranch+".."+st.Branch)
		st.Unmerged = gitworktree.ParseRevListCount(out, err)
	}
	return st, nil
}

func missingFolderError(ctx context.Context, dir string) error {
	lang := i18n.From(ctx)
	if lang == "" {
		lang = i18n.Default
	}
	data, _ := json.Marshal(map[string]string{"delivered": "none", "path": dir})
	return &rpc.Error{
		Code:    proto.CodeNoFolder,
		Message: i18n.T(lang, "apierr-apierr.no_folder_here", i18n.Args{"path": dir}),
		Data:    data,
	}
}

// absGit is a rev-parse path option's answer as an absolute, clean path (git before 2.31 has no --path-format).
func (n *Service) absGit(ctx context.Context, dir, option string) (string, error) {
	out, err := n.git(ctx, dir, "rev-parse", option)
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return pathutil.Real(filepath.Clean(p)), nil
}

// RemoveWorktree takes away one of Persona's worktrees, and its branch when asked. Refused: a folder that is not
// one of them (the worktree's own folder, not one inside it), one an agent still runs in, uncommitted changes, and
// deleting a branch with commits the main checkout's branch lacks, unless the user confirmed it (force).
func (n *Service) RemoveWorktree(ctx context.Context, kind, path string, deleteBranch, force bool) (proto.WorktreeRemoved, error) {
	var res proto.WorktreeRemoved
	p := proto.ExpandHome(strings.TrimSpace(path), n.home)
	st, err := n.WorktreeStatus(ctx, kind, p)
	if err != nil {
		return res, err
	}
	if !st.Worktree || !st.Ours || st.Root == "" || pathutil.Real(filepath.Clean(p)) != pathutil.Real(st.Path) {
		return res, operationRefusal("not_our_worktree", "this folder is not a worktree Persona made", nil)
	}
	if n.AgentRunsIn(st.Path) {
		return res, operationRefusal("worktree_in_use", "an agent still runs in this worktree", nil)
	}
	if st.Dirty != 0 && !force {
		return res, operationRefusal("worktree_dirty", "the worktree has uncommitted changes", map[string]any{"dirty": st.Dirty})
	}
	if deleteBranch && st.Unmerged != 0 && !force {
		return res, operationRefusal("worktree_unmerged", "the branch has commits that are not on the main branch",
			map[string]any{"unmerged": st.Unmerged, "main_branch": st.MainBranch})
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	if _, err := n.gitTimed(ctx, st.Root, time.Minute, append(args, "--", st.Path)...); err != nil {
		return res, operationRefusal("worktree_failed", GitFailure(err), nil)
	}
	res.Removed = true
	if deleteBranch && st.Branch != "" {
		flag := "-d"
		if force {
			flag = "-D"
		}
		if _, err := n.git(ctx, st.Root, "branch", flag, st.Branch); err != nil {
			return res, operationRefusal("worktree_failed", GitFailure(err), map[string]any{"removed": true})
		}
		res.BranchDeleted = true
	}
	return res, nil
}

// AgentRunsIn: a live agent's folder is dir or inside it.
func (n *Service) AgentRunsIn(dir string) bool {
	d := pathutil.Real(filepath.Clean(dir))
	for _, cwd := range n.worktrees.Agents.LiveDirectories() {
		if filepath.IsAbs(cwd) && pathutil.WithinFolder(pathutil.Real(cwd), d) {
			return true
		}
	}
	return false
}

// ReclaimWorktrees removes idle linked checkouts using an explicit allowlist and the Manager's open to-do references.
// The owner-driven RemoveWorktree contract has separate confirmation semantics.
func (n *Service) ReclaimWorktrees(ctx context.Context, req proto.WorktreeReclaim) ([]string, error) {
	if req.Protected == nil {
		return nil, operationRefusal("bad_request", "worktree reclaim requires a complete directory reference list", nil)
	}
	home := pathutil.Real(n.home)
	if !filepath.IsAbs(home) {
		return nil, nil
	}
	if err := n.worktrees.Agents.Refresh(ctx); err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	repos := map[string]bool{}
	addRepo := func(dir string) {
		if dir = proto.ExpandHome(dir, n.home); filepath.IsAbs(dir) {
			repos[pathutil.Real(dir)] = true
		}
	}
	for _, dir := range req.Directories {
		addRepo(dir)
	}
	for _, cwd := range n.worktrees.Agents.LiveDirectories() {
		addRepo(cwd)
	}
	protected := make([]string, 0, len(req.Protected))
	for _, dir := range req.Protected {
		if p := proto.ExpandHome(dir, n.home); filepath.IsAbs(p) {
			protected = append(protected, pathutil.Real(p))
		}
	}
	for _, space := range n.worktrees.Agents.Spaces() {
		addRepo(space.Cwd)
		addRepo(space.ProjectPath)
		if filepath.IsAbs(space.Cwd) && slices.ContainsFunc(req.Protected, func(ref string) bool {
			return ref == space.ID || ref == space.Label || ref == space.DisplayName
		}) {
			protected = append(protected, pathutil.Real(space.Cwd))
		}
	}
	for _, wt := range discoverWorktreeDirs(filepath.Join(home, ".herdr", "worktrees"), int(^uint(0)>>1)) {
		paths[wt.path] = true
		addRepo(wt.repoRoot)
	}
	for _, dir := range slices.Sorted(maps.Keys(repos)) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if out, err := n.git(ctx, dir, "worktree", "list", "--porcelain", "-z"); err == nil {
			for _, path := range linkedWorktreePaths(out) {
				paths[path] = true
			}
		}
	}
	var removed []string
	for _, dir := range slices.Sorted(maps.Keys(paths)) {
		if ctx.Err() != nil {
			return removed, ctx.Err()
		}
		if n.reclaimWorktree(ctx, dir, home, protected) {
			removed = append(removed, dir)
		}
	}
	return removed, nil
}

func linkedWorktreePaths(porcelain string) []string {
	var paths []string
	for token := range strings.SplitSeq(porcelain, "\x00") {
		if p, ok := strings.CutPrefix(token, "worktree "); ok && filepath.IsAbs(p) {
			paths = append(paths, p)
		}
	}
	if len(paths) > 0 {
		return paths[1:]
	}
	return nil
}

func reclaimableWorktreePath(dir, root, home string) bool {
	release := filepath.Join(home, "swarm-release")
	for _, excluded := range []string{"/tmp", pathutil.Real("/tmp"), release, pathutil.Real(release)} {
		if pathutil.WithinFolder(dir, excluded) {
			return false
		}
	}
	herdr, sibling := filepath.Join(home, ".herdr", "worktrees"), filepath.Join(filepath.Dir(root), ".worktrees")
	return dir != root && (dir != herdr && pathutil.WithinFolder(dir, herdr) ||
		dir != sibling && pathutil.WithinFolder(dir, sibling))
}

func (n *Service) reclaimWorktree(ctx context.Context, dir, home string, protected []string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !idlereap.WorktreeQuiet(n.now(), info.ModTime()) {
		return false
	}
	realDir := pathutil.Real(dir)
	if slices.ContainsFunc(protected, func(p string) bool { return pathutil.WithinFolder(p, realDir) }) ||
		n.AgentRunsIn(realDir) {
		return false
	}
	gitDir, err := n.absGit(ctx, dir, "--git-dir")
	if err != nil {
		return false
	}
	common, err := n.absGit(ctx, dir, "--git-common-dir")
	if err != nil || gitDir == common {
		return false
	}
	out, err := n.git(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return false
	}
	first, _, _ := strings.Cut(out, "\x00")
	root, listed := strings.CutPrefix(first, "worktree ")
	if !listed || !filepath.IsAbs(root) {
		return false
	}
	realRoot := pathutil.Real(root)
	if !reclaimableWorktreePath(realDir, realRoot, home) ||
		!slices.ContainsFunc(linkedWorktreePaths(out), func(path string) bool {
			return pathutil.Real(path) == realDir
		}) {
		return false
	}
	index, err := n.git(ctx, dir, "ls-files", "-v", "-z")
	if err != nil || slices.ContainsFunc(strings.Split(index, "\x00"), func(line string) bool {
		// Git status cannot attest tracked files hidden by skip-worktree or assume-unchanged.
		return len(line) > 0 && (line[0] == 'S' || line[0] >= 'a' && line[0] <= 'z')
	}) || n.worktreeDirtyCount(ctx, dir) != 0 {
		return false
	}
	main := n.worktreeMainRef(ctx, root)
	if main == "" {
		return false
	}
	ancestor, unmerged := n.worktreeIntegration(ctx, dir, main)
	if unmerged != 0 {
		return false
	}
	branch, _ := n.git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch = strings.TrimSpace(branch)
	if !quietWorktreeFiles(ctx, dir, gitDir, n.now()) || n.AgentRunsIn(dir) {
		return false
	}
	if _, err := n.gitTimed(ctx, root, time.Minute, "worktree", "remove", "--", dir); err != nil {
		return false
	}
	if ancestor && branch != "" && "refs/heads/"+branch != main {
		if _, err := n.git(ctx, root, "merge-base", "--is-ancestor", "refs/heads/"+branch, main); err == nil {
			_, _ = n.git(ctx, root, "branch", "-d", "--", branch)
		}
	}
	return true
}

// Files and per-worktree metadata both record changes, including checkouts and edits later restored to HEAD.
func quietWorktreeFiles(ctx context.Context, dir, gitDir string, now time.Time) bool {
	recent := errors.New("worktree changed during the quiet period")
	quiet := func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !idlereap.WorktreeQuiet(now, info.ModTime()) {
			return recent
		}
		return nil
	}
	return filepath.WalkDir(dir, quiet) == nil && filepath.WalkDir(gitDir, quiet) == nil
}

func (n *Service) worktreeMainRef(ctx context.Context, root string) string {
	refs := []string{"refs/heads/main", "refs/heads/master"}
	if ref, err := n.git(ctx, root, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
		ref = strings.TrimSpace(ref)
		if branch, ok := strings.CutPrefix(ref, "refs/remotes/origin/"); ok {
			refs = append([]string{"refs/heads/" + branch, ref}, refs...)
		}
	}
	for _, ref := range refs {
		if _, err := n.git(ctx, root, "show-ref", "--verify", "--quiet", ref); err == nil {
			return ref
		}
	}
	return ""
}

func (n *Service) worktreeDirtyCount(ctx context.Context, dir string) int {
	out, err := n.git(ctx, dir, "--no-optional-locks", "-c", "core.fsmonitor=false", "status", "--porcelain=v1", "-z",
		"--no-renames", "--untracked-files=all", "--ignored=matching", "--ignore-submodules=none")
	if err != nil {
		return -1
	}
	return strings.Count(out, "\x00")
}

func (n *Service) worktreeIntegration(ctx context.Context, dir, main string) (ancestor bool, unmerged int) {
	if _, err := n.git(ctx, dir, "merge-base", "--is-ancestor", "HEAD", main); err == nil {
		return true, 0
	}
	// git cherry compares patches of ordinary commits. A merge can carry its own changes.
	merges, err := n.git(ctx, dir, "rev-list", "--count", "--merges", main+"..HEAD")
	if err != nil {
		return false, -1
	}
	count, err := strconv.Atoi(strings.TrimSpace(merges))
	if err != nil {
		return false, -1
	}
	out, err := n.git(ctx, dir, "cherry", main, "HEAD")
	if err != nil {
		return false, -1
	}
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "+ ") {
			count++
		}
	}
	return false, count
}
