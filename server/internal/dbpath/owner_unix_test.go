//go:build unix

package dbpath

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// The new hub of a switch takes this lock once, right after the old one gave it back.
func TestAReleasedWriterLockIsFreeWhileAChildBeingStartedStillHasTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "hub.db")
	release, err := LockWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockWriter(path); !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("a second writer beside the first: %v", err)
	}
	testhome.CopyOpenFile(t, path+".writer.lock")
	release()

	next, err := LockWriter(path)
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	defer next()
	release() // the hub gives it back twice on its way out; that leaves the next writer's alone
	if _, err := LockWriter(path); !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("a second writer beside the next: %v", err)
	}
}
