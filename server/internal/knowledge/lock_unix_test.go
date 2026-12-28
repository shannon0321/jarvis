//go:build unix

package knowledge

import (
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/testhome"
)

func TestAReleasedLockIsFreeWhileAChildBeingStartedStillHasTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.lock")
	release, held, err := tryLock(path, true)
	if err != nil || !held {
		t.Fatalf("first lock: held=%v err=%v", held, err)
	}
	testhome.CopyOpenFile(t, path)
	release()

	release, held, err = tryLock(path, false)
	if err != nil || !held {
		t.Fatalf("after the release: held=%v err=%v", held, err)
	}
	release()
}
