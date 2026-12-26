package db

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	sessionArchivesSetting = "sessions.archived"
	nativeArchivesSetting  = "sessions.archived.native"
)

type legacySessionArchive struct {
	SessionArchive
	Session proto.Session `json:"session"`
}

func archiveSettingID(machine, session string) string {
	key, _ := json.Marshal([2]string{machine, session})
	return string(key)
}

func storedSettingValue(t *testing.T, d *DB, key string) string {
	t.Helper()
	var value string
	if err := d.QueryRow(t.Context(), `SELECT value FROM settings WHERE key = $1`, key).Scan(&value); err != nil {
		t.Fatalf("read setting %s: %v", key, err)
	}
	return value
}

func TestSessionArchivesBackfillAndLegacySettings(t *testing.T) {
	ctx := t.Context()
	previous := fstest.MapFS{}
	if err := fs.WalkDir(migrations, "migrations/manager", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() >= "20261225192016_session_archives.sql" {
			return err
		}
		body, err := fs.ReadFile(migrations, path)
		previous[path] = &fstest.MapFile{Data: body}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "manager.sqlite")
	old, err := openFile(ctx, path, ManagerSet, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := old.migrateFrom(ctx, previous); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 25, 1, 2, 3, 987654321, time.UTC)
	closed := at.Add(time.Nanosecond)
	row := proto.Session{MachineID: "demo", SessionID: `demo-"odd".session`, Title: "Example archive", UpdatedAt: at,
		SourceKind: proto.SourceRuntime, LastText: "Preview", Activity: "Transient work", Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}}
	row.SetAliases([]string{"demo-alias"})
	key := archiveSettingID(row.MachineID, row.SessionID)
	visibility := SessionArchive{Session: SummarizeArchive(row), Archived: true, ExplicitRestore: true, ChangedAt: at,
		ClosedAt: closed, ForcedWaitStatus: proto.StatusBlocked}
	native := NativeSessionArchive{MachineID: row.MachineID, SessionID: row.SessionID,
		Archived: true, State: "unsupported", Error: "invalid_session_id", At: closed}
	owner := NativeArchiveOwner{Connected: at, Source: proto.SourceRuntime, Instance: "demo-runtime", Present: true}
	nativeOnly := NativeSessionArchive{MachineID: "demo", SessionID: "demo-native", Archived: true,
		State: "pending", Tries: 8, Blocked: &owner, At: at}
	if err := old.PutSettings(ctx, map[string]any{
		sessionArchivesSetting: map[string]legacySessionArchive{key: {SessionArchive: visibility, Session: row}},
		nativeArchivesSetting: map[string]NativeSessionArchive{
			key: native, archiveSettingID(nativeOnly.MachineID, nativeOnly.SessionID): nativeOnly,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if count, err := old.NorthStarWeeklyArchiveCount(ctx, closed); err != nil || count != 1 {
		t.Fatalf("pre-migration archive count: %d %v", count, err)
	}
	stale := visibility
	stale.Archived, stale.ChangedAt = false, at.Truncate(time.Second)
	if err := old.PutSetting(ctx, sessionArchivesSetting, map[string]any{
		key:             legacySessionArchive{SessionArchive: visibility, Session: row},
		"demo-old-key":  legacySessionArchive{SessionArchive: stale, Session: row},
		"demo-no-id":    json.RawMessage(`{"session":{"machine_id":"demo"}}`),
		"demo-non-row":  "invalid entry",
		"demo-no-times": json.RawMessage(`{"changed_at":"2026-12-25T01:02:03Z","closed_at":"","session":{"machine_id":"demo","session_id":"demo-no-times","updated_at":""}}`),
	}); err != nil {
		t.Fatal(err)
	}
	old.Close()

	d, err := Open(ctx, path, ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.migrateFrom(ctx, migrations); err != nil {
		t.Fatal(err)
	}
	if count, err := d.NorthStarWeeklyArchiveCount(ctx, at); err != nil || count != 0 {
		t.Fatalf("archive exactly at the age cutoff: %d %v", count, err)
	}
	if count, err := d.NorthStarWeeklyArchiveCount(ctx, closed); err != nil || count != 1 {
		t.Fatalf("normalized archive count: %d %v", count, err)
	}
	got, ok, err := d.SessionArchive(ctx, row.MachineID, row.SessionID)
	if err != nil || !ok || !got.Archived || !got.ExplicitRestore || got.ChangedAt != at || got.ClosedAt != closed ||
		got.ForcedWaitStatus != proto.StatusBlocked || got.Session.UpdatedAt != at || got.Session.OfflineSession().Activity != "" ||
		strings.Join(got.Session.Aliases, ",") != "demo-alias" || !got.Session.Terminal {
		t.Fatalf("backfill visibility: ok=%v err=%v row=%+v", ok, err, got)
	}
	terminal, ok, err := d.NativeSessionArchive(ctx, row.MachineID, row.SessionID)
	if err != nil || !ok || terminal.State != "unsupported" || terminal.Blocked != nil || terminal.At != closed || terminal.Error != native.Error {
		t.Fatalf("backfill terminal native state: ok=%v err=%v row=%+v", ok, err, terminal)
	}
	if rows, err := d.NativeSessionArchives(ctx, row.MachineID, []string{row.SessionID, row.SessionID, "demo-missing"}); err != nil || len(rows) != 1 || rows[0] != terminal {
		t.Fatalf("batch native lookup: %+v %v", rows, err)
	}
	if noTimes, ok, err := d.SessionArchive(ctx, "demo", "demo-no-times"); err != nil || !ok || !noTimes.ClosedAt.IsZero() || !noTimes.Session.UpdatedAt.IsZero() {
		t.Fatalf("empty legacy timestamps: ok=%v err=%v row=%+v", ok, err, noTimes)
	}
	if work, err := d.NativeSessionArchiveWork(ctx, row.MachineID); err != nil || len(work) != 1 ||
		work[0].SessionID != nativeOnly.SessionID || work[0].Blocked == nil || *work[0].Blocked != owner || work[0].Tries != 8 {
		t.Fatalf("restart work must exclude the permanent refusal and retain the owner fence: %+v, %v", work, err)
	}
	visibility.ChangedAt = closed.Add(time.Nanosecond)
	if err := d.PutSetting(ctx, sessionArchivesSetting, map[string]legacySessionArchive{
		key: {SessionArchive: visibility, Session: row},
	}); err != nil {
		t.Fatal(err)
	}

	// Replaying the migration itself leaves the primary row alone even if the mirror differs.
	ddl, err := fs.ReadFile(migrations, "migrations/manager/20261225192016_session_archives.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, string(ddl)); err != nil {
		t.Fatal(err)
	}
	got, ok, err = d.SessionArchive(ctx, row.MachineID, row.SessionID)
	if err != nil || !ok || !got.Archived || got.ChangedAt != at {
		t.Fatalf("migration replay replaced primary visibility: ok=%v err=%v row=%+v", ok, err, got)
	}
	legacyVisibility := storedSettingValue(t, d, sessionArchivesSetting)
	legacyNative := storedSettingValue(t, d, nativeArchivesSetting)
	visibility.Archived, visibility.ClosedAt, visibility.ForcedWaitStatus = false, time.Time{}, ""
	native.Archived, native.State, native.Error, native.Via = false, "done", "", "demo"
	if err := d.PutSessionArchives(ctx, []SessionArchive{visibility}, &native); err != nil {
		t.Fatal(err)
	}
	if count, err := d.NorthStarWeeklyArchiveCount(ctx, closed); err != nil || count != 0 {
		t.Fatalf("archive count after restoring visibility: %d %v", count, err)
	}
	if got, ok, err := d.NativeSessionArchive(ctx, native.MachineID, native.SessionID); err != nil || !ok || got != native {
		t.Fatalf("normalized native update: ok=%v err=%v row=%+v", ok, err, got)
	}
	d.Close()
	old, err = openFile(ctx, path, ManagerSet, "rw")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := old.migrateFrom(ctx, previous); err != nil {
		t.Fatal(err)
	}
	if storedSettingValue(t, old, sessionArchivesSetting) != legacyVisibility {
		t.Fatal("archive write changed the legacy visibility setting")
	}
	if storedSettingValue(t, old, nativeArchivesSetting) != legacyNative {
		t.Fatal("archive write changed the legacy native setting")
	}
}

func TestSessionArchivesIgnoreNonObjectSettings(t *testing.T) {
	ctx := t.Context()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ddl, err := fs.ReadFile(migrations, "migrations/manager/20261225192016_session_archives.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{nil, "", []string{"demo"}} {
		if err := d.PutSettings(ctx, map[string]any{sessionArchivesSetting: value, nativeArchivesSetting: value}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(ctx, string(ddl)); err != nil {
			t.Fatalf("backfill from %T: %v", value, err)
		}
		legacy := storedSettingValue(t, d, nativeArchivesSetting)
		if err := d.PutNativeSessionArchive(ctx, NativeSessionArchive{MachineID: "demo", SessionID: "demo-session", State: "pending"}); err != nil {
			t.Fatal(err)
		}
		if storedSettingValue(t, d, nativeArchivesSetting) != legacy {
			t.Fatalf("native write changed the %T legacy setting", value)
		}
	}
}

func TestSessionArchivesConcurrentVisibilityAndNativeWrites(t *testing.T) {
	ctx := t.Context()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	vis := SessionArchive{Session: ArchiveSummary{MachineID: "demo", SessionID: "demo-session", LastText: strings.Repeat("·", 181)}}
	native := NativeSessionArchive{MachineID: vis.Session.MachineID, SessionID: vis.Session.SessionID, State: "pending"}
	at := time.Date(2026, 12, 25, 1, 2, 3, 0, time.UTC)
	var writers sync.WaitGroup
	writers.Go(func() {
		for i := range 20 {
			vis.Archived, vis.ChangedAt = i%2 == 0, at.Add(time.Duration(i))
			if err := d.PutSessionArchives(ctx, []SessionArchive{vis}, nil); err != nil {
				t.Error(err)
				return
			}
		}
	})
	writers.Go(func() {
		for i := range 20 {
			native.Archived, native.At = i%2 == 0, at.Add(time.Duration(i))
			if i == 19 {
				native.State, native.Error = "unsupported", "no_folder"
			}
			if err := d.PutNativeSessionArchive(ctx, native); err != nil {
				t.Error(err)
				return
			}
		}
	})
	writers.Wait()
	got, ok, err := d.SessionArchive(ctx, "demo", "demo-session")
	if err != nil || !ok || got.Archived || got.ChangedAt != vis.ChangedAt || got.Session.LastText != strings.Repeat("·", 180) {
		t.Fatalf("visibility was lost: ok=%v err=%v row=%+v", ok, err, got)
	}
	var missingTimestamps bool
	if err := d.QueryRow(ctx, `SELECT closed_at IS NULL AND session_updated_at IS NULL FROM session_archives
		WHERE machine_id = 'demo' AND session_id = 'demo-session'`).Scan(&missingTimestamps); err != nil || !missingTimestamps {
		t.Fatalf("unset timestamps are NULL: %v %v", missingTimestamps, err)
	}
	gotNative, ok, err := d.NativeSessionArchive(ctx, "demo", "demo-session")
	if err != nil || !ok || gotNative != native {
		t.Fatalf("native state was lost: ok=%v err=%v row=%+v", ok, err, gotNative)
	}
	if _, err := d.Exec(ctx, `CREATE TRIGGER reject_native_archive BEFORE UPDATE OF native_state ON session_archives
		BEGIN SELECT RAISE(ABORT, 'demo native archive rejected'); END`); err != nil {
		t.Fatal(err)
	}
	vis.Archived, native.Archived = true, true
	if err := d.PutSessionArchives(ctx, []SessionArchive{vis}, &native); err == nil || !strings.Contains(err.Error(), "demo native archive rejected") {
		t.Fatalf("native archive failure: %v", err)
	}
	got, _, err = d.SessionArchive(ctx, "demo", "demo-session")
	if err != nil || got.Archived {
		t.Fatalf("failed archive changed visibility: %+v %v", got, err)
	}
}
