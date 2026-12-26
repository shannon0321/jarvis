package idlereap

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestWorktreeCheckEnforcesAllFailSafePreconditions(t *testing.T) {
	t.Parallel()
	clean := proto.WorktreeStatus{
		Worktree:   true,
		Ours:       true,
		Path:       "/home/dev/.herdr/worktrees/app/persona-fix",
		Root:       "/home/dev/src/app",
		Branch:     "persona/fix",
		MainBranch: "main",
		Dirty:      0,
		Unmerged:   0,
	}
	if ok, reason := WorktreeCheck(clean); !ok || reason != "" {
		t.Fatalf("clean merged managed worktree rejected: ok=%v reason=%q", ok, reason)
	}

	cases := []struct {
		name string
		edit func(*proto.WorktreeStatus)
		want string
	}{
		{"not a worktree", func(s *proto.WorktreeStatus) { s.Worktree = false }, "not_a_worktree"},
		{"not managed by persona", func(s *proto.WorktreeStatus) { s.Ours = false }, "not_managed_worktree"},
		{"missing root", func(s *proto.WorktreeStatus) { s.Root = "" }, "missing_worktree_root"},
		{"path equals main checkout", func(s *proto.WorktreeStatus) { s.Path = s.Root }, "main_checkout"},
		{"dirty working tree", func(s *proto.WorktreeStatus) { s.Dirty = 2 }, "dirty(2)"},
		{"git status failed", func(s *proto.WorktreeStatus) { s.Dirty = -1 }, "git_status_unavailable"},
		{"detached head", func(s *proto.WorktreeStatus) { s.Branch = "" }, "detached_head"},
		{"unknown main branch", func(s *proto.WorktreeStatus) { s.MainBranch = "" }, "unknown_main_branch"},
		{"checked out on main branch", func(s *proto.WorktreeStatus) { s.Branch = "main" }, "on_main_branch"},
		{"unmerged commits", func(s *proto.WorktreeStatus) { s.Unmerged = 1 }, "unmerged(1)"},
		{"merge status unavailable", func(s *proto.WorktreeStatus) { s.Unmerged = -1 }, "merge_status_unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := clean
			tc.edit(&st)
			if ok, reason := WorktreeCheck(st); ok || reason != tc.want {
				t.Fatalf("WorktreeCheck = (%v, %q), want (false, %q)", ok, reason, tc.want)
			}
		})
	}
}

func TestWorktreeReclaimerSafelyRemovesCleanMergedAndSkipsUnsafe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	var r WorktreeReclaimer
	var removed []string
	var logs []string
	statusCalls := map[string]int{}

	statuses := map[string]proto.WorktreeStatus{
		"/wt/clean": {Worktree: true, Ours: true, Path: "/wt/clean", Root: "/src/app", Branch: "persona/a", MainBranch: "main"},
		"/wt/dirty": {Worktree: true, Ours: true, Path: "/wt/dirty", Root: "/src/app", Branch: "persona/b", MainBranch: "main", Dirty: 1},
		"/wt/unm":   {Worktree: true, Ours: true, Path: "/wt/unm", Root: "/src/app", Branch: "persona/c", MainBranch: "main", Unmerged: 2},
		"/src/app":  {Worktree: false, Ours: false, Path: "/src/app"},
		"/wt/act":   {Worktree: true, Ours: true, Path: "/wt/act", Root: "/src/app", Branch: "persona/d", MainBranch: "main"},
	}
	statusFn := func(_ context.Context, _, dir string) (proto.WorktreeStatus, error) {
		statusCalls[dir]++
		switch dir {
		case "/wt/err":
			return proto.WorktreeStatus{}, errors.New("offline")
		case "/wt/missing":
			return proto.WorktreeStatus{}, fmt.Errorf("status: %w", &rpc.Error{Code: proto.CodeNoFolder, Message: "directory gone"})
		}
		return statuses[dir], nil
	}
	removeFn := func(_ context.Context, _, path string) (proto.WorktreeRemoved, error) {
		removed = append(removed, path)
		return proto.WorktreeRemoved{Removed: true, BranchDeleted: true}, nil
	}
	logf := func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}

	candidates := []WorktreeCandidate{
		{TodoID: "todo_clean", Machine: "box", Dir: "/wt/clean"},
		{TodoID: "todo_dirty", Machine: "box", Dir: "/wt/dirty"},
		{TodoID: "todo_unm", Machine: "box", Dir: "/wt/unm"},
		{TodoID: "todo_main", Machine: "box", Dir: "/src/app"},
		{TodoID: "todo_act", Machine: "box", Dir: "/wt/act"},
		{TodoID: "todo_err", Machine: "box", Dir: "/wt/err"},
		{TodoID: "todo_missing", Machine: "other-box", Dir: "/wt/missing"},
	}
	activeDirs := map[[2]string]bool{{"box", "/wt/act"}: true}

	r.Reclaim(ctx, now, 10*time.Minute, candidates, activeDirs, statusFn, removeFn, logf)
	if len(removed) != 1 || removed[0] != "/wt/clean" {
		t.Fatalf("removed = %v, want only [/wt/clean]", removed)
	}
	if statusCalls["/wt/act"] != 0 {
		t.Fatalf("active directory was probed: %d", statusCalls["/wt/act"])
	}

	// Within the retry window, the other machine is absent and present skips stay backed off.
	r.Reclaim(ctx, now.Add(time.Minute), 10*time.Minute, candidates[1:len(candidates)-1], activeDirs, statusFn, removeFn, logf)
	if statusCalls["/wt/dirty"] != 1 || statusCalls["/wt/unm"] != 1 || statusCalls["/src/app"] != 1 {
		t.Fatalf("backoff did not hold: %v", statusCalls)
	}
	if statusCalls["/wt/missing"] != 1 || statusCalls["/wt/err"] != 1 {
		t.Fatalf("status failures were re-probed within backoff: %v", statusCalls)
	}

	// After retry window, main checkout stays permanently skipped, while previously dirty worktree retries once clean.
	statuses["/wt/dirty"] = proto.WorktreeStatus{Worktree: true, Ours: true, Path: "/wt/dirty", Root: "/src/app", Branch: "persona/b", MainBranch: "main"}
	r.Reclaim(ctx, now.Add(15*time.Minute), 10*time.Minute, candidates[1:], activeDirs, statusFn, removeFn, logf)
	if statusCalls["/src/app"] != 1 {
		t.Fatalf("non-worktree main repo was re-probed after permanent skip: %d", statusCalls["/src/app"])
	}
	if statusCalls["/wt/missing"] != 1 || statusCalls["/wt/err"] != 2 {
		t.Fatalf("want zero additional probes for the returning machine and one transient retry: %v", statusCalls)
	}
	if len(removed) != 2 || removed[1] != "/wt/dirty" {
		t.Fatalf("cleaned worktree was not reclaimed after backoff: %v", removed)
	}
	if strings.Count(strings.Join(logs, "\n"), "worktree reclaim: skip todo_missing") != 1 {
		t.Fatalf("want one missing directory skip log: %v", logs)
	}
}
