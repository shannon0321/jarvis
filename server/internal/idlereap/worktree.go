package idlereap

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// WorktreeCandidate is a closed to-do's directory on a computer that may be an isolated worktree Persona created.
type WorktreeCandidate struct {
	TodoID  string
	Machine string
	Dir     string
	DoneAt  time.Time
}

// WorktreeCheck applies strict fail-safe preconditions before an isolated worktree may be auto-reclaimed.
// Every precondition must hold:
//  1. Linked Git worktree created under Persona's managed checkouts directory (never the main checkout or a manual tree).
//  2. Completely clean working tree (git status --porcelain reported 0 modified, staged, or untracked entries).
//  3. HEAD is on a named branch distinct from MainBranch with 0 unmerged commits relative to MainBranch.
//
// If any condition is false or uncertain, it returns (false, reason) so the caller skips safely.
func WorktreeCheck(st proto.WorktreeStatus) (bool, string) {
	switch {
	case !st.Worktree:
		return false, "not_a_worktree"
	case !st.Ours:
		return false, "not_managed_worktree"
	case strings.TrimSpace(st.Path) == "" || strings.TrimSpace(st.Root) == "":
		return false, "missing_worktree_root"
	case proto.NodeClean(st.Path) == proto.NodeClean(st.Root):
		return false, "main_checkout"
	case st.Dirty < 0:
		return false, "git_status_unavailable"
	case st.Dirty > 0:
		return false, fmt.Sprintf("dirty(%d)", st.Dirty)
	case strings.TrimSpace(st.Branch) == "":
		return false, "detached_head"
	case strings.TrimSpace(st.MainBranch) == "":
		return false, "unknown_main_branch"
	case st.Branch == st.MainBranch:
		return false, "on_main_branch"
	case st.Unmerged < 0:
		return false, "merge_status_unavailable"
	case st.Unmerged > 0:
		return false, fmt.Sprintf("unmerged(%d)", st.Unmerged)
	}
	return true, ""
}

type worktreeAttempt struct {
	at        time.Time
	reason    string
	permanent bool
}

// WorktreeReclaimer tracks per-(machine, dir) reclaim attempts with backoff and fail-safe skip logging.
// Its zero value is ready for use.
type WorktreeReclaimer struct {
	mu    sync.Mutex
	tried map[[2]string]worktreeAttempt
}

// Reclaim checks eligible closed-task candidates and removes only isolated worktrees that pass WorktreeCheck and
// are not referenced by activeDirs (any open to-do or running Agent). Every failure or unmet precondition is fail-safe:
// it logs once per reason/backoff window and leaves the worktree untouched.
func (r *WorktreeReclaimer) Reclaim(
	ctx context.Context,
	now time.Time,
	retry time.Duration,
	candidates []WorktreeCandidate,
	activeDirs map[[2]string]bool,
	statusFn func(ctx context.Context, machine, dir string) (proto.WorktreeStatus, error),
	removeFn func(ctx context.Context, machine, path string) (proto.WorktreeRemoved, error),
	logf func(string, ...any),
) {
	if len(candidates) == 0 || statusFn == nil || removeFn == nil {
		return
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	present := make(map[[2]string]bool, len(candidates))
	for _, c := range candidates {
		dir := strings.TrimSpace(c.Dir)
		if c.Machine == "" || dir == "" {
			continue
		}
		key := [2]string{c.Machine, proto.NodeClean(dir)}
		if present[key] {
			continue
		}
		present[key] = true
		if activeDirs[key] {
			continue
		}
		if r.skipLocked(key, now, retry) {
			continue
		}
		st, err := statusFn(ctx, c.Machine, dir)
		if err != nil {
			var refusal *rpc.Error
			permanent := errors.As(err, &refusal) && refusal.Code == proto.CodeNoFolder
			r.record(key, now, "status_error: "+err.Error(), permanent, func(reason string) {
				logf("worktree reclaim: skip %s (%s:%s): %s", c.TodoID, c.Machine, dir, reason)
			})
			continue
		}
		ok, reason := WorktreeCheck(st)
		if !ok {
			perm := reason == "not_a_worktree" || reason == "not_managed_worktree" || reason == "main_checkout"
			r.record(key, now, reason, perm, func(why string) {
				if !perm {
					logf("worktree reclaim: skip %s (%s:%s): %s", c.TodoID, c.Machine, st.Path, why)
				}
			})
			continue
		}
		pathKey := [2]string{c.Machine, proto.NodeClean(st.Path)}
		if activeDirs[pathKey] {
			r.record(key, now, "active_worktree", false, nil)
			continue
		}
		res, err := removeFn(ctx, c.Machine, st.Path)
		if err != nil {
			r.record(key, now, "remove_refused: "+err.Error(), false, func(why string) {
				logf("worktree reclaim: skip %s (%s:%s): %s", c.TodoID, c.Machine, st.Path, why)
			})
			continue
		}
		r.forget(key)
		if res.Removed {
			logf("worktree reclaim: removed clean merged worktree for %s (%s:%s, branch=%s, branch_deleted=%v)",
				c.TodoID, c.Machine, st.Path, st.Branch, res.BranchDeleted)
		}
	}
	r.prune(present)
}

// ReclaimRPC is Reclaim wired to a generic node RPC caller (`worktree.status` and `worktree.remove`).
func (r *WorktreeReclaimer) ReclaimRPC(
	ctx context.Context,
	now time.Time,
	retry time.Duration,
	candidates []WorktreeCandidate,
	activeDirs map[[2]string]bool,
	call func(ctx context.Context, machine, method string, params any, out any) error,
	logf func(string, ...any),
) {
	if len(candidates) == 0 || call == nil {
		return
	}
	r.Reclaim(ctx, now, retry, candidates, activeDirs,
		func(ctx context.Context, machine, dir string) (proto.WorktreeStatus, error) {
			cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			var st proto.WorktreeStatus
			return st, call(cctx, machine, "worktree.status", map[string]any{"cwd": dir}, &st)
		},
		func(ctx context.Context, machine, path string) (proto.WorktreeRemoved, error) {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			var res proto.WorktreeRemoved
			return res, call(cctx, machine, "worktree.remove", map[string]any{"path": path, "delete_branch": true, "force": false}, &res)
		},
		logf)
}

func (r *WorktreeReclaimer) skipLocked(key [2]string, now time.Time, retry time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.tried[key]
	if !ok {
		return false
	}
	return a.permanent || retry > 0 && now.Sub(a.at) < retry
}

func (r *WorktreeReclaimer) record(key [2]string, now time.Time, reason string, permanent bool, onNew func(string)) {
	r.mu.Lock()
	if r.tried == nil {
		r.tried = map[[2]string]worktreeAttempt{}
	}
	prev, had := r.tried[key]
	r.tried[key] = worktreeAttempt{at: now, reason: reason, permanent: permanent}
	r.mu.Unlock()
	if onNew != nil && (!had || prev.reason != reason) {
		onNew(reason)
	}
}

func (r *WorktreeReclaimer) forget(key [2]string) {
	r.mu.Lock()
	delete(r.tried, key)
	r.mu.Unlock()
}

func (r *WorktreeReclaimer) prune(present map[[2]string]bool) {
	r.mu.Lock()
	// A machine's candidates can be absent while the machine is unreachable.
	for k, a := range r.tried {
		if !present[k] && !a.permanent {
			delete(r.tried, k)
		}
	}
	r.mu.Unlock()
}
