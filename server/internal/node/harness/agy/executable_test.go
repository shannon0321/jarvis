package agy

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFindExecutableWithoutLoginShell(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	name := "agy"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	install := func(dir string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("fixture"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	vendor := install(filepath.Join(home, ".local", "share", "antigravity-cli", "bin"))
	if got := FindExecutable(home, nil); got != vendor {
		t.Fatalf("vendor executable = %q, want %q", got, vendor)
	}
	wrapper := install(filepath.Join(home, ".local", "bin"))
	if got := FindExecutable(home, nil); got != wrapper {
		t.Fatalf("wrapper = %q, want %q", got, wrapper)
	}
}
