package nodeupdate

import (
	"context"
	"errors"
	"os"
	"runtime"
	"testing"
)

// A deployment that arrives after Begin invalidates the upload's disk snapshot.
func TestCommitRefusesWhenExecutableIdentityChanged(t *testing.T) {
	m, data, _ := testManager(t)
	id := receive(t, m, data, spec(data, "next"))
	replaceExternally(t, m.exe, []byte("independent deployment"))
	if _, err := m.Commit(context.Background(), id, nil); err == nil {
		t.Fatal("commit installed over a replaced executable")
	}
	if got, _ := os.ReadFile(m.exe); string(got) != "independent deployment" {
		t.Fatalf("commit overwrote an unstaged file: %q", got)
	}
	if _, err := os.Stat(markerPath(m.exe)); !os.IsNotExist(err) {
		t.Fatal("refused commit left a pending marker")
	}
}

func TestRetargetedExecutableLinkRequiresAFreshUpload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating executable links can require elevated permissions on Windows")
	}
	m, data, _ := testManager(t)
	first := m.exe
	second := first + ".other"
	if err := copyFile(first, second); err != nil {
		t.Fatal(err)
	}
	m.launchPath = first + ".link"
	if err := os.Symlink(first, m.launchPath); err != nil {
		t.Fatal(err)
	}
	p := spec(data, "next")
	id := receive(t, m, data, p)
	tmp := m.launchPath + ".new"
	if err := os.Symlink(second, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, m.launchPath); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Commit(t.Context(), id, nil); !errors.Is(err, errSuperseded) {
		t.Fatalf("link changed during upload: %v", err)
	}
	id = receive(t, m, data, p)
	if _, err := m.Commit(t.Context(), id, nil); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(m.launchPath); err != nil || target != second ||
		hash(t, first) == p.SHA256 || hash(t, second) != p.SHA256 {
		t.Fatalf("retry did not update only the new link target: %q, %v", target, err)
	}
}

func TestNewUploadUsesStableExternalInstallForRollback(t *testing.T) {
	m, data, _ := testManager(t)
	old, _ := fixtures(t)
	external := m.exe + ".external"
	if err := copyFile(old, external); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(external, m.exe); err != nil {
		t.Fatal(err)
	}
	m.version = "still-running-an-older-build"
	id := receive(t, m, data, spec(data, "next"))
	if _, err := m.Commit(t.Context(), id, nil); err != nil {
		t.Fatal(err)
	}
	pending, err := loadPending(markerPath(m.exe))
	if err != nil || pending.From != "old" || pending.OldHash != hash(t, old) || pending.NewHash != hash(t, m.exe) {
		t.Fatalf("rollback did not bind the actual disk version: %+v, %v", pending, err)
	}
}
