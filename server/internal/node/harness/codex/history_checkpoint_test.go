package codex

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func TestHistoryCheckpointProjectsOnlyProvenAppends(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "history.sqlite")
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	thread := AppThread{ID: "ffffffff", Paginated: true}
	first := indexedRow{Ordinal: 1, TurnID: "first", Status: "completed", TerminalAt: new(int64(3)), DurationMS: 10,
		CreatedAtMS: 1000, ItemJSON: `{"type":"userMessage","id":"input","content":[{"type":"text","text":"First example"}]}`, UpdatedAt: new(int64(2))}
	second := indexedRow{Ordinal: 4, TurnID: "second", Status: "completed", TerminalAt: new(int64(6)), DurationMS: 20,
		ItemJSON: `{"type":"agentMessage","id":"answer","text":"Next example","phase":"final_answer"}`, UpdatedAt: new(int64(5))}
	read := func(previous any, wantsGuard bool, result ...indexedRow) transcript.IndexedUpdate {
		t.Helper()
		got, err := ReadHistoryUpdate(ctx, db, thread, previous, func(_ context.Context, _, stmt string, into any) error {
			t.Helper()
			if strings.Contains(stmt, "i.updated_at_ordinal >=") != wantsGuard {
				t.Fatalf("unexpected checkpoint query:\n%s", stmt)
			}
			*(into.(*[]indexedRow)) = result
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	cold := read(nil, false, indexedRow{Next: 4, After: -1}, first)
	appended := read(cold.Checkpoint, true, indexedRow{Next: 7, After: 1}, second)
	want, _ := projectHistoryRows(thread, []indexedRow{first, second}, historyCheckpoint{})
	if cold.Append || !appended.Append || !reflect.DeepEqual(append(cold.Records, appended.Records...), want) {
		t.Fatalf("suffix did not reproduce cold history: cold=%+v appended=%+v want=%+v", cold.Records, appended.Records, want)
	}
	hidden := read(appended.Checkpoint, true, indexedRow{Next: 8, After: 4},
		indexedRow{Ordinal: 7, TurnID: "running", Status: "inProgress"})
	if !hidden.Append || len(hidden.Records) != 0 {
		t.Fatalf("a hidden running turn should advance the checkpoint without emitting records: %+v", hidden)
	}
	replaced := read(hidden.Checkpoint, true, indexedRow{Next: 9, After: -1}, first, second)
	if replaced.Append || !reflect.DeepEqual(replaced.Records, want) {
		t.Fatalf("unproven prefix did not return a full snapshot: %+v", replaced)
	}
}

func TestHistoryCheckpointFallsBackForLegacySchemas(t *testing.T) {
	t.Parallel()
	db := filepath.Join(t.TempDir(), "history.sqlite")
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	thread := AppThread{ID: "ffffffff", Paginated: true}
	queries := 0
	query := func(_ context.Context, _, stmt string, into any) error {
		queries++
		if strings.Contains(stmt, "updated_at_ordinal") {
			return os.ErrInvalid
		}
		*(into.(*[]indexedRow)) = []indexedRow{{Ordinal: 1, TurnID: "first", Status: "completed", DurationMS: 10}}
		return nil
	}
	update, err := ReadHistoryUpdate(context.Background(), db, thread, nil, query)
	if err != nil || update.Append || len(update.Records) != 3 {
		t.Fatalf("legacy read: update=%+v err=%v", update, err)
	}
	if queries != 2 {
		t.Fatalf("legacy read called %d queries, want 2", queries)
	}
	queries = 0
	again, err := ReadHistoryUpdate(context.Background(), db, thread, update.Checkpoint, query)
	if err != nil || again.Append || len(again.Records) != 3 || queries != 1 {
		t.Fatalf("legacy repeat: queries=%d update=%+v err=%v", queries, again, err)
	}
}

func TestHistoryCheckpointFallsBackWhenOneOrdinalNamesMultipleTurns(t *testing.T) {
	t.Parallel()
	db := filepath.Join(t.TempDir(), "history.sqlite")
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	thread := AppThread{ID: "ffffffff", Paginated: true}
	first := indexedRow{Ordinal: 1, TurnID: "first", Status: "completed", DurationMS: 10}
	second := indexedRow{Ordinal: 1, TurnID: "second", Status: "completed", DurationMS: 20}
	update, err := ReadHistoryUpdate(context.Background(), db, thread, nil, func(_ context.Context, _, stmt string, into any) error {
		rows := []indexedRow{first, second}
		if strings.Contains(stmt, "updated_at_ordinal") {
			rows = append([]indexedRow{{Next: 4, After: -1}}, rows...)
		} else {
			rows[1].Ordinal++
		}
		*(into.(*[]indexedRow)) = rows
		return nil
	})
	if err != nil || update.Append || len(update.Records) != 5 {
		t.Fatalf("shared ordinal merged two turns: %+v, %v", update, err)
	}
}
