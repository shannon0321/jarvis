package machine

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	storageGitCmdTimeout    = 5 * time.Second
	storageStaleWorktreeAge = 7 * 24 * time.Hour
	storageMaxWorktreeScans = 48
)

// scanGitWorktreesHotspot inspects Persona/herdr worktree roots for large or stale Git worktrees.
func scanGitWorktreesHotspot(ctx context.Context, deps storageDeps, maxDepth int) (proto.StorageHotspotCategory, bool) {
	roots := worktreeScanRoots(deps)
	cat := proto.StorageHotspotCategory{
		ID:     proto.StorageCategoryGitWorktrees,
		Status: proto.StorageStatusEmpty,
	}
	if len(roots) > 0 {
		cat.Path = storageTilde(deps.home, roots[0])
	}
	var items []proto.StorageHotspotItem
	var totalBytes, staleBytes int64
	prunableRepos, seen := map[string]bool{}, map[string]bool{}
	repoDirs := append([]string{}, deps.worktreeDirs...)
	budget := storageMaxWalkEntries
	cutoff := deps.now().Add(-storageStaleWorktreeAge)
	git := &Service{worktrees: WorktreeDependencies{GitTimed: func(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, min(timeout, storageGitCmdTimeout))
		defer cancel()
		out, err := deps.runCmd(ctx, "git", append([]string{"-C", dir}, args...)...)
		return string(out), err
	}}}
	partial := false
	add := func(wt discoveredWorktree, pruneSource bool) {
		if seen[wt.path] {
			return
		}
		if ctx.Err() != nil || len(items) == storageMaxWorktreeScans {
			partial = true
			return
		}
		seen[wt.path] = true
		sz, _, done := boundedDirSize(ctx, wt.path, maxDepth, &budget)
		partial = partial || !done
		totalBytes += sz
		stale := wt.broken || wt.modTime.Before(cutoff)
		detail := "active"
		if wt.broken {
			detail = "broken"
		} else if stale {
			detail = "stale"
		}
		if wt.repoRoot != "" && pruneSource {
			prunableRepos[wt.repoRoot] = true
		}
		if wt.repoRoot != "" && !wt.broken {
			dirty, unmerged := git.worktreeDirtyCount(ctx, wt.path), -1
			if main := git.worktreeMainRef(ctx, wt.repoRoot); main != "" {
				_, unmerged = git.worktreeIntegration(ctx, wt.path, main)
			}
			detail = fmt.Sprintf("%s dirty=%d unmerged=%d", detail, dirty, unmerged)
			if !reclaimableWorktreePath(wt.path, pathutil.Real(wt.repoRoot), pathutil.Real(deps.home)) || dirty != 0 || unmerged != 0 {
				detail += " report_only"
			} else if stale {
				staleBytes += sz
			}
		}
		items = append(items, proto.StorageHotspotItem{
			Label: wt.label, Path: storageTilde(deps.home, wt.path), Bytes: sz, Stale: stale, Detail: detail,
		})
	}
	if deps.home != "" {
		roots = append(roots, filepath.Join(deps.home, "swarm-release"))
	}
	for _, root := range roots {
		realRoot, err := guardStorageDirAnyRoot([]string{deps.home, deps.dataDir}, root)
		if err != nil {
			continue
		}
		for _, wt := range discoverWorktreeDirs(realRoot, storageMaxWorktreeScans+1-len(items)) {
			add(wt, root != filepath.Join(deps.home, "swarm-release"))
			if wt.repoRoot != "" && !wt.broken {
				repoDirs = append(repoDirs, wt.repoRoot)
			}
		}
	}
	slices.Sort(repoDirs)
	for _, dir := range slices.Compact(repoDirs) {
		if ctx.Err() != nil || len(items) == storageMaxWorktreeScans {
			partial = true
			break
		}
		if !filepath.IsAbs(dir) {
			continue
		}
		out, err := git.git(ctx, dir, "worktree", "list", "--porcelain", "-z")
		if err != nil {
			continue
		}
		first, _, _ := strings.Cut(out, "\x00")
		repo, _ := strings.CutPrefix(first, "worktree ")
		for _, path := range linkedWorktreePaths(out) {
			if seen[path] || path != pathutil.Real(path) {
				continue
			}
			if info, err := os.Lstat(path); err == nil && info.IsDir() {
				add(discoveredWorktree{label: filepath.Base(path), path: path, repoRoot: repo, modTime: info.ModTime()}, false)
			}
		}
	}

	slices.SortFunc(items, func(a, b proto.StorageHotspotItem) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Path, b.Path))
	})
	cat.ItemCount = len(items)
	if len(items) > storageMaxCategoryItems {
		items = items[:storageMaxCategoryItems]
	}
	cat.Items = items
	cat.Bytes = totalBytes
	cat.ReclaimableBytes = staleBytes
	if len(prunableRepos) > 0 {
		cat.Cleanable = true
		cat.CleanupTargetID = proto.StorageTargetGitWorktreesPrune
		cat.Note = "prune_metadata_only"
	}
	if partial {
		cat.Status = proto.StorageStatusPartial
	} else if len(items) > 0 {
		cat.Status = proto.StorageStatusOK
	}
	return cat, partial
}

type discoveredWorktree struct {
	label    string
	path     string
	repoRoot string
	broken   bool
	modTime  time.Time
}

func worktreeScanRoots(deps storageDeps) []string {
	var candidates []string
	if deps.home != "" {
		candidates = append(candidates,
			filepath.Join(deps.home, ".herdr", "worktrees"),
			filepath.Join(deps.home, "worktrees"),
		)
	}
	if deps.dataDir != "" {
		candidates = append(candidates, filepath.Join(deps.dataDir, "worktrees"))
	}
	var out []string
	seen := map[string]bool{}
	for _, c := range candidates {
		clean := filepath.Clean(c)
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out
}

// discoverWorktreeDirs looks 1 or 2 levels deep under a worktrees root (<root>/<wt> or <root>/<repo>/<wt>).
func discoverWorktreeDirs(root string, limit int) []discoveredWorktree {
	if limit <= 0 {
		return nil
	}
	topEntries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []discoveredWorktree
	inspect := func(dir, label string) bool {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			return false
		}
		gitPath := filepath.Join(dir, ".git")
		gitInfo, err := os.Lstat(gitPath)
		if err != nil {
			return false
		}
		repoRoot, broken := parseWorktreeGitPointer(dir, gitPath, gitInfo)
		out = append(out, discoveredWorktree{
			label:    label,
			path:     dir,
			repoRoot: repoRoot,
			broken:   broken,
			modTime:  info.ModTime(),
		})
		return true
	}
	for _, e := range topEntries {
		if len(out) >= limit {
			break
		}
		if !e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
			continue
		}
		p := filepath.Join(root, e.Name())
		if inspect(p, e.Name()) {
			continue
		}
		subEntries, err := os.ReadDir(p)
		if err != nil {
			continue
		}
		for _, sub := range subEntries {
			if len(out) >= limit {
				break
			}
			if !sub.IsDir() || sub.Type()&fs.ModeSymlink != 0 {
				continue
			}
			inspect(filepath.Join(p, sub.Name()), e.Name()+"/"+sub.Name())
		}
	}
	return out
}

func parseWorktreeGitPointer(wtDir, gitPath string, info fs.FileInfo) (repoRoot string, broken bool) {
	if info.IsDir() {
		return "", false
	}
	b, err := os.ReadFile(gitPath)
	if err != nil {
		return "", true
	}
	line := strings.TrimSpace(string(b))
	target, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return "", true
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Clean(filepath.Join(wtDir, target))
	}
	if _, err := os.Stat(target); err != nil {
		broken = true
	}
	// Resolve owning repo from .../.git/worktrees/<name>
	cleanTarget := filepath.ToSlash(filepath.Clean(target))
	if idx := strings.LastIndex(cleanTarget, "/.git/worktrees/"); idx > 0 {
		repoRoot = filepath.FromSlash(cleanTarget[:idx])
	}
	return repoRoot, broken
}

func cleanupGitWorktreesPrune(ctx context.Context, deps storageDeps, dryRun bool) proto.StorageCleanupItem {
	item := proto.StorageCleanupItem{
		TargetID: proto.StorageTargetGitWorktreesPrune,
		Action:   "git worktree prune",
		Status:   proto.StorageCleanupMissing,
	}
	if _, err := deps.lookPath("git"); err != nil {
		item.Status = proto.StorageCleanupSkipped
		item.Error = "git not installed"
		return item
	}
	repoSet := map[string]bool{}
	for _, root := range worktreeScanRoots(deps) {
		realRoot, err := guardStorageDirAnyRoot([]string{deps.home, deps.dataDir}, root)
		if err != nil {
			continue
		}
		for _, wt := range discoverWorktreeDirs(realRoot, storageMaxWorktreeScans) {
			if wt.repoRoot != "" {
				repoSet[wt.repoRoot] = true
			}
		}
	}
	if len(repoSet) == 0 {
		return item
	}
	repos := make([]string, 0, len(repoSet))
	for r := range repoSet {
		repos = append(repos, r)
	}
	slices.Sort(repos)
	item.Path = storageTilde(deps.home, repos[0])
	if dryRun {
		item.Status = proto.StorageCleanupPreview
		return item
	}
	for _, repo := range repos {
		cmdCtx, cancel := context.WithTimeout(ctx, storageGitCmdTimeout)
		_, err := deps.runCmd(cmdCtx, "git", "-C", repo, "worktree", "prune")
		cancel()
		if err != nil {
			item.Status = proto.StorageCleanupFailed
			item.Error = sanitizeStorageErr(deps.home, err)
			return item
		}
	}
	item.Status = proto.StorageCleanupCleaned
	return item
}
