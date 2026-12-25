package node

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"
)

func TestNodeSessionScopeUsageRejectsOtherCwdsAndSymlinkEscapes(t *testing.T) {
	n := scopedTestNode(t)
	ownClaude := scopeClaudeTranscript(t, n.sessionScope.claude, "aaaaaaaa-0000-0000-0000-000000000011", n.sessionScope.dir)
	scopeClaudeTranscript(t, n.sessionScope.claude, "aaaaaaaa-0000-0000-0000-000000000012", n.sessionScope.dir+"-other")
	externalClaude := scopeClaudeTranscript(t, filepath.Join(n.home, ".claude"), "aaaaaaaa-0000-0000-0000-000000000013", n.sessionScope.dir)
	if err := os.Symlink(externalClaude, filepath.Join(filepath.Dir(ownClaude), filepath.Base(externalClaude))); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	const ownID = "bbbbbbbb-0000-0000-0000-000000000011"
	const otherID = "bbbbbbbb-0000-0000-0000-000000000012"
	const externalID = "bbbbbbbb-0000-0000-0000-000000000013"
	fixture := filepath.Join(n.dir, "fixture")
	writeRollout(t, fixture, ownID, n.sessionScope.dir, now, now)
	writeRollout(t, fixture, otherID, n.sessionScope.dir+"-other", now, now)
	if err := os.Rename(filepath.Join(fixture, ".codex", "sessions"), filepath.Join(n.sessionScope.codex, "sessions")); err != nil {
		t.Fatal(err)
	}
	ownCodex := rolloutPath(n.sessionScope.codex, ownID)
	writeRollout(t, n.home, externalID, n.sessionScope.dir, now, now)
	externalCodex := rolloutPath(filepath.Join(n.home, ".codex"), externalID)
	if err := os.Symlink(externalCodex, filepath.Join(filepath.Dir(ownCodex), filepath.Base(externalCodex))); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range n.usageFiles(now.Add(-time.Hour)) {
		got = append(got, f.path)
	}
	want := []string{ownClaude, ownCodex}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("usage transcripts escaped scope: got %v, want %v", got, want)
	}
}
