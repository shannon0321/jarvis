//go:build !windows

package node

import (
	"context"
	"testing"

	"golang.org/x/sys/unix"
)

// The assistant's shell is interactive (-ic), so under a node with a terminal (personad node in the foreground, go test
// in a terminal) one that shares the node's session stops for good reaching for that terminal, before the CLI ever
// starts (#3265). A session of its own has no terminal to reach for.
func TestAssistantShellHasItsOwnSession(t *testing.T) {
	f := cliTestBash(t)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "hello", nil, "acceptEdits", "high", cliExec())
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	pid := f.proc(id).cmd.Process.Pid
	if sid, err := unix.Getsid(pid); err != nil || sid != pid {
		t.Fatalf("the assistant's shell is in session %d (%v), want its own %d", sid, err, pid)
	}
	if pgid, err := unix.Getpgid(pid); err != nil || pgid != pid {
		t.Fatalf("the assistant's shell is in process group %d (%v), want its own %d: a stop reaches its children by it", pgid, err, pid)
	}
}
