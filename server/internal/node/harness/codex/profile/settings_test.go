package profile

import (
	"path/filepath"
	"strings"
	"testing"
)

// The app shows the node's details as written (iOS does not look them up): they say what an option does in plain
// words and never name a config.toml value (#3855).
func TestCodexDetailsNameNoOptionValue(t *testing.T) {
	settings, err := Settings(filepath.Join(t.TempDir(), "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range settings {
		for _, o := range s.Options {
			if strings.Contains(s.Detail, o) {
				t.Errorf("%s: detail %q names the option %q", s.Key, s.Detail, o)
			}
		}
	}
}
