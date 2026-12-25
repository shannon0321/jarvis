package sessionlist

import (
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAStaleSnapshotCannotReplaceANewerDeletion(t *testing.T) {
	t.Parallel()
	latest := time.Now()
	notes := ByMachine{"machine-a": {"session-a": latest}}
	older := ByMachine{"machine-a": {"session-a": latest.Add(-time.Hour)}}
	if got := notes.Merge(older)["machine-a"]["session-a"]; !got.Equal(latest) {
		t.Fatalf("got deletion time %s, want %s", got, latest)
	}
}

func TestRecentDirectoriesRequireAVisibleSessionButKeepSharedFolders(t *testing.T) {
	t.Parallel()
	rows := []proto.Session{{SessionID: "deleted", Cwd: "/gone"},
		{SessionID: "archived", Cwd: "/archived", Archived: true},
		{SessionID: "live", Cwd: "/shared/"}}
	notes := Notes{"deleted": time.Now()}
	rows = Visible(rows, func(s proto.Session) bool { return s.Archived || notes.Hidden(s) })
	got := RecentDirectories(rows, []proto.RecentDir{{Path: "/gone"}, {Path: "/archived"}, {Path: "/shared"}, {Path: "/"}})
	if !slices.EqualFunc(got, []string{"/shared"}, func(a proto.RecentDir, b string) bool { return a.Path == b }) {
		t.Fatalf("recent directories = %v", got)
	}
}

func TestDeletedHistoricalAliasDoesNotHideNewerRotatedSession(t *testing.T) {
	t.Parallel()
	deletedAt := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	notes := Notes{"desktop-prior": deletedAt}

	rotated := proto.Session{
		SessionID:  "desktop-current",
		Agent:      "claude",
		SourceKind: proto.SourceClaudeDesktop,
		Status:     proto.StatusIdle,
		UpdatedAt:  deletedAt.Add(72 * time.Hour),
	}
	rotated.SetAliases([]string{"desktop-prior"})
	if notes.Hidden(rotated) || !notes.DeletedAt(rotated).IsZero() {
		t.Fatalf("stale alias tombstone hid newer rotated desktop session: deletedAt=%s", notes.DeletedAt(rotated))
	}

	rotatedOffline := rotated
	rotatedOffline.Status = proto.StatusOffline
	if notes.Hidden(rotatedOffline) {
		t.Fatal("stale alias tombstone hid rotated desktop session after it went offline")
	}

	// Without activity after the alias deletion, the alias tombstone still applies.
	unchanged := rotatedOffline
	unchanged.UpdatedAt = deletedAt
	if !notes.Hidden(unchanged) {
		t.Fatal("unchanged session bypassed its deleted alias tombstone")
	}

	// Deleting the rotated session itself hides it until newer activity or explicit restore.
	laterDelete := rotated.UpdatedAt.Add(time.Minute)
	notes["desktop-current"] = laterDelete
	if !notes.Hidden(rotated) || !notes.DeletedAt(rotated).Equal(laterDelete) {
		t.Fatalf("direct deletion did not hide rotated session: deletedAt=%s", notes.DeletedAt(rotated))
	}

	// Native deletion on the node stays hidden regardless of timestamps.
	nativeGone := rotated
	nativeGone.UpdatedAt = laterDelete.Add(time.Hour)
	nativeGone.SetDeleted(true)
	if !notes.Hidden(nativeGone) {
		t.Fatal("native deletion was revived by newer activity")
	}

	// Antigravity aliases remain durably hidden regardless of activity or status.
	agyRow := proto.Session{
		SessionID:  "agy-pane",
		Agent:      "agy",
		SourceKind: proto.SourceRuntime,
		Status:     proto.StatusWorking,
		UpdatedAt:  deletedAt.Add(72 * time.Hour),
	}
	agyRow.SetAliases([]string{"agy-cascade"})
	agyNotes := Notes{"agy-cascade": deletedAt}
	if !agyNotes.Hidden(agyRow) {
		t.Fatal("Antigravity alias deletion did not stay durable")
	}
}

func TestExternalClaudeSessionResumedAfterDeletionReappears(t *testing.T) {
	t.Parallel()
	deletedAt := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	notes := Notes{"session-1": deletedAt}

	externalCases := []struct {
		name string
		row  proto.Session
	}{
		{
			name: "claude desktop",
			row:  proto.Session{SessionID: "session-1", Agent: "claude", SourceKind: proto.SourceClaudeDesktop, Status: proto.StatusIdle, UpdatedAt: deletedAt.Add(-time.Hour)},
		},
		{
			name: "claude terminal",
			row:  proto.Session{SessionID: "session-1", Agent: "claude", SourceKind: proto.SourceClaudeTerminal, Status: proto.StatusIdle, UpdatedAt: deletedAt.Add(-time.Hour)},
		},
		{
			name: "offline external claude cli",
			row:  proto.Session{SessionID: "session-1", Agent: "claude", Status: proto.StatusOffline, UpdatedAt: deletedAt.Add(-time.Hour)},
		},
	}
	for _, tc := range externalCases {
		if !notes.Hidden(tc.row) {
			t.Fatalf("%s: deleted session without new activity should stay hidden", tc.name)
		}
		resumed := tc.row
		resumed.UpdatedAt = deletedAt.Add(time.Minute)
		if notes.Hidden(resumed) {
			t.Fatalf("%s: session with newer activity after deletion stayed hidden", tc.name)
		}
		working := tc.row
		working.Status = proto.StatusWorking
		if notes.Hidden(working) {
			t.Fatalf("%s: actively working session stayed hidden", tc.name)
		}
	}

	// Persona-managed, runtime, and Codex sessions remain durably deleted.
	durableCases := []struct {
		name string
		row  proto.Session
	}{
		{
			name: "persona-managed claude pane",
			row:  proto.Session{SessionID: "session-1", Agent: "claude", PaneID: "w1:p1", StartedByPersona: true, Status: proto.StatusWorking, UpdatedAt: deletedAt.Add(time.Hour)},
		},
		{
			name: "runtime claude",
			row:  proto.Session{SessionID: "session-1", Agent: "claude", SourceKind: proto.SourceRuntime, Status: proto.StatusWorking, UpdatedAt: deletedAt.Add(time.Hour)},
		},
		{
			name: "codex history",
			row:  proto.Session{SessionID: "session-1", Agent: "codex", SourceKind: "codex_history", Status: proto.StatusWorking, UpdatedAt: deletedAt.Add(time.Hour)},
		},
	}
	for _, tc := range durableCases {
		if !notes.Hidden(tc.row) {
			t.Fatalf("%s: durable deletion was unexpectedly revived", tc.name)
		}
	}

	// DeletionTime absorbs minor forward clock skew from a node's UpdatedAt.
	now := deletedAt
	skewed := proto.Session{UpdatedAt: now.Add(5 * time.Second)}
	if got := DeletionTime(now, skewed); !got.Equal(skewed.UpdatedAt) {
		t.Fatalf("DeletionTime(skewed) = %s, want %s", got, skewed.UpdatedAt)
	}
	if got := DeletionTime(now, proto.Session{UpdatedAt: now.Add(-time.Minute)}); !got.Equal(now) {
		t.Fatalf("DeletionTime(older) = %s, want %s", got, now)
	}
}
