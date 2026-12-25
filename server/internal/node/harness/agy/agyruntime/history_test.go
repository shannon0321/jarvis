package agyruntime

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestHistoryPagesBeyondTheLiveWindowAndSkipsReservedSlots(t *testing.T) {
	t.Parallel()
	const old = "22222222-3333-4444-8555-666666666666"
	const empty = "33333333-4444-4555-8666-777777777777"
	root, workspace := t.TempDir(), t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	write := func(path string, at time.Time) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{"type":"USER_INPUT","source":"USER_EXPLICIT"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join("brain", fixtureCascade, ".system_generated", "logs", "transcript.jsonl"), now.Add(-time.Hour))
	write(filepath.Join("conversations", old+".pb"), now.Add(-40*24*time.Hour))
	write(filepath.Join("conversations", empty+".db"), now.Add(-time.Hour))
	if err := os.MkdirAll(filepath.Join(root, "brain", empty), 0o700); err != nil {
		t.Fatal(err)
	}
	r := newTestRuntime(t, RuntimeConfig{Data: root, Home: filepath.Join(root, "account"), State: filepath.Join(root, "sessions.json")})
	writeInventoryCache(t, root, map[string]diskMetadata{
		fixtureCascade: fixtureMetadata(workspace, now.Add(-time.Hour)),
		old:            fixtureMetadata(workspace, now.Add(-40*24*time.Hour)),
	})
	if _, err := r.refreshInventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(r.sessions) != 1 || r.sessions["agy-"+fixtureCascade].Conversation != fixtureCascade {
		t.Fatalf("live inventory = %+v", r.sessions)
	}
	out, err := runtimeCall(t, r, "sessions.history", "", map[string]any{"since": now.Add(-90 * 24 * time.Hour).Format(time.RFC3339), "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	page := out.(map[string]any)
	if rows := page["rows"].([]row); len(rows) != 1 || rows[0].Conversation != fixtureCascade || page["complete"] != true || page["next_cursor"] == nil {
		t.Fatalf("first page = %+v", page)
	}
	out, err = runtimeCall(t, r, "sessions.history", "", map[string]any{
		"since": now.Add(-90 * 24 * time.Hour).Format(time.RFC3339), "limit": 1, "cursor": page["next_cursor"],
	})
	if err != nil {
		t.Fatal(err)
	}
	page = out.(map[string]any)
	if rows := page["rows"].([]row); len(rows) != 1 || rows[0].Conversation != old || page["complete"] != true {
		t.Fatalf("last page = %+v", page)
	}
	items, err := runtimeCall(t, r, "session.items", "agy-"+old, nil)
	if err != nil || items.(map[string]any)["agy_conversation"] != old {
		t.Fatalf("direct historical ref = %+v, %v", items, err)
	}
	if _, err := r.lookup(t.Context(), "agy-"+empty); err == nil {
		t.Fatal("an unused database slot looked like a conversation")
	}
}

func TestClosingDoesNotArchiveAndExplicitArchiveRemainsRestorable(t *testing.T) {
	t.Parallel()
	id := "agy-" + fixtureCascade
	r := newTestRuntime(t, RuntimeConfig{State: filepath.Join(t.TempDir(), "sessions.json")})
	r.sessions[id] = row{sessionRow: sessionRow{SessionID: id, Status: proto.StatusIdle, UpdatedAt: time.Now().Add(-time.Hour)},
		nativeRow: nativeRow{Conversation: fixtureCascade}}
	if _, err := runtimeCall(t, r, "session.close", id, nil); err != nil || r.sessions[id].Archived {
		t.Fatalf("closing an idle session archived it: %v", err)
	}
	if _, err := runtimeCall(t, r, "session.archive", id, nil); err != nil || !r.sessions[id].Archived {
		t.Fatalf("archive = %v", err)
	}
	history, err := runtimeCall(t, r, "sessions.history", "", map[string]any{"since": "2020-01-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	rows := history.(map[string]any)["rows"].([]row)
	if len(rows) != 1 || !rows[0].Archived || rows[0].Conversation != fixtureCascade {
		t.Fatalf("the archived cascade vanished: %+v", rows)
	}
	if _, err := runtimeCall(t, r, "session.unarchive", id, nil); err != nil || r.sessions[id].Archived {
		t.Fatalf("restoring the same cascade failed: %v", err)
	}
}
