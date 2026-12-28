package tasks

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// repositoryNode is a computer that gives one answer about any directory.
type repositoryNode struct {
	WorkspaceNode
	status proto.WorktreeStatus
	err    error
}

func (n repositoryNode) WorktreeStatus(context.Context, string, string) (proto.WorktreeStatus, error) {
	return n.status, n.err
}

func (repositoryNode) ReadRepositoryRoot(status proto.WorktreeStatus) string {
	if status.Worktree {
		return status.Root
	}
	return status.Path
}

func TestAnAgentOpensInTheMainCheckoutOfALinkedWorktree(t *testing.T) {
	t.Parallel()
	const main, blue = "/code/main", "/code/.worktrees/blue"
	linked := proto.WorktreeStatus{Worktree: true, Path: blue, Root: main}
	gone := &rpc.Error{Code: proto.CodeNoFolder, Message: "no such folder"}
	for _, tc := range []struct {
		name, path, last string
		status           proto.WorktreeStatus
		err              error
		repository, home string // home "": the computer has not said
	}{
		{name: "linked worktree", path: blue, status: linked, repository: main, home: main},
		{name: "folder in a linked worktree", path: blue + "/server", status: linked, repository: main, home: main},
		{name: "linked worktree of an unnamed main checkout", path: blue, status: proto.WorktreeStatus{Worktree: true, Path: blue}, home: blue},
		{name: "main checkout", path: main, status: proto.WorktreeStatus{Path: main}, repository: main, home: main},
		{name: "folder in the main checkout", path: main + "/server", status: proto.WorktreeStatus{Path: main}, repository: main, home: main + "/server"},
		{name: "no repository", path: "/notes", home: "/notes"},
		{name: "removed worktree", path: blue, last: main, err: gone, repository: main, home: main},
		{name: "removed folder of no known repository", path: blue, err: gone},
		{name: "no answer", path: blue, last: main, err: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := New(Dependencies{Workspaces: repositoryNode{status: tc.status, err: tc.err}, Logf: t.Logf})
			got := d.ResolveRepository(t.Context(), "box", tc.path, tc.last)
			if got.Is("box", tc.path) != (tc.home != "") || got.Repository != tc.repository || got.Home() != tc.home {
				t.Fatalf("%+v opens in %q, want repository %q and %q", got, got.Home(), tc.repository, tc.home)
			}
			if got.Is("mac", tc.path) || got.Is("box", tc.path+"/other") {
				t.Fatalf("%+v answers for another folder", got)
			}
		})
	}
}
