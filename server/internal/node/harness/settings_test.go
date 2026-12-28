package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A settings file can be a repository's: one that is no regular file, or longer than any is, is not read.
func TestReadSettingsReadsASettingsFile(t *testing.T) {
	dir := t.TempDir()
	device, long, plain := filepath.Join(dir, "device"), filepath.Join(dir, "long"), filepath.Join(dir, "plain")
	if err := os.Symlink(os.DevNull, device); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{long: "{}" + strings.Repeat(" ", maxSettings), plain: `{"a":1}`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{device, long} {
		if s, err := ReadSettings(path); err == nil {
			t.Errorf("%s: %v", path, s)
		}
	}
	for path, want := range map[string]int{plain: 1, filepath.Join(dir, "missing"): 0} {
		if s, err := ReadSettings(path); err != nil || len(s) != want {
			t.Errorf("%s: %v, %v", path, s, err)
		}
	}
}
