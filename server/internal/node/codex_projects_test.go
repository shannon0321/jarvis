package node

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"
)

func TestParseCodexDesktopProjectIDUsesVerifiedNativeAliases(t *testing.T) {
	home := t.TempDir()
	canonicalHome := codex.CanonicalHome(home, "")
	previous := readCodexProjectSelection
	t.Cleanup(func() { readCodexProjectSelection = previous })
	readCodexProjectSelection = func(got string) (desktop.ProjectSnapshot, error) {
		if got != canonicalHome {
			t.Fatalf("read home = %q, want %q", got, canonicalHome)
		}
		return desktop.ProjectSnapshot{
			Projects:         map[string]desktop.Project{"legacy": {}, "native-only": {}, "old-only": {}},
			NativeProjectIDs: map[string]string{"native": "legacy", "native-only": "native-only"},
		}, nil
	}
	for _, tc := range []struct{ source, want string }{
		{"", ""},
		{desktop.ProjectID(canonicalHome, "legacy"), "native"},
		{desktop.ProjectID(canonicalHome, "native"), "native"},
		{desktop.ProjectID(canonicalHome, "native-only"), "native-only"},
	} {
		got, err := parseCodexDesktopProjectID(home, tc.source)
		if err != nil || got != tc.want {
			t.Errorf("parse %q = %q, %v; want %q", tc.source, got, err, tc.want)
		}
	}
	for _, id := range []string{"old-only", "missing", " "} {
		if _, err := parseCodexDesktopProjectID(home, desktop.ProjectID(canonicalHome, id)); err == nil {
			t.Errorf("accepted unavailable selection %q", id)
		}
	}
	if _, err := parseCodexDesktopProjectID(home, desktop.ProjectID(filepath.Join(home, "other"), "native")); err == nil {
		t.Fatal("accepted another Codex profile")
	}
	readCodexProjectSelection = func(string) (desktop.ProjectSnapshot, error) {
		return desktop.ProjectSnapshot{}, errors.New("snapshot unavailable")
	}
	if _, err := parseCodexDesktopProjectID(home, desktop.ProjectID(canonicalHome, "native")); err == nil {
		t.Fatal("accepted unavailable snapshot")
	}
	readCodexProjectSelection = func(string) (desktop.ProjectSnapshot, error) {
		return desktop.ProjectSnapshot{
			Projects:         map[string]desktop.Project{"legacy": {}},
			NativeProjectIDs: map[string]string{"first": "legacy", "second": "legacy"},
		}, nil
	}
	if _, err := parseCodexDesktopProjectID(home, desktop.ProjectID(canonicalHome, "legacy")); err == nil {
		t.Fatal("accepted ambiguous native mappings")
	}
}
