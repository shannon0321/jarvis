package transcript

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

func assertTurnSnapshot(t *testing.T, f *File) turnmodel.Snapshot {
	t.Helper()
	got, want := f.TurnSnapshot(), turnmodel.Reduce(f.items)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("incremental snapshot %+v differs from full reduction %+v", got, want)
	}
	return got
}

func refreshTurnSnapshot(t *testing.T, f *File) turnmodel.Snapshot {
	t.Helper()
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	return assertTurnSnapshot(t, f)
}

func TestTurnSnapshotObservesAppendsAndSkipsEmptyLines(t *testing.T) {
	t.Parallel()
	head, tail := &tline{}, &tline{}
	head.user("u1", "", "An example request", 1)
	f := NewParsedFile(writeLines(t, head), Sources{Agent: "claude"})
	before := refreshTurnSnapshot(t, f)
	if before.Turn == nil || !before.Turn.Open {
		t.Fatalf("prompt did not open a turn: %+v", before.Turn)
	}
	reducer := f.turns.reducer
	tail.turnEnd("t1", "u1", 2)
	appendLines(t, f.Path, tail)
	after := refreshTurnSnapshot(t, f)
	if f.turns.reducer != reducer || after.Turn == nil || after.Turn.Open || !before.Turn.Open {
		t.Fatalf("append did not close the same turn while preserving its earlier snapshot: before=%+v after=%+v", before.Turn, after.Turn)
	}
	var blank tline
	blank.add("")
	appendLines(t, f.Path, &blank)
	if got := refreshTurnSnapshot(t, f); got.Turn != after.Turn {
		t.Fatal("an unchanged item stream replaced the snapshot")
	}
}

func TestTurnSnapshotDropsRewoundStateAndRestoresItOnRevocation(t *testing.T) {
	t.Parallel()
	head := &tline{}
	head.user("u1", "", "An example request", 1)
	head.reply("a1", "u1", "An example answer", 2)
	head.user("u2", "a1", "A follow-up request", 3)
	head.reply("a2", "u2", "A follow-up answer", 4)
	f := NewParsedFile(writeLines(t, head), Sources{Agent: "claude"})
	before := refreshTurnSnapshot(t, f)
	if before.Turn == nil {
		t.Fatal("follow-up turn is missing")
	}
	if _, ok := f.RewoundAt("u2"); !ok {
		t.Fatal("rewind did not find the follow-up")
	}
	rewound := assertTurnSnapshot(t, f)
	if rewound.Turn == nil || rewound.Turn.ID == before.Turn.ID {
		t.Fatalf("rewind kept the discarded turn: %+v", rewound.Turn)
	}

	tail := &tline{}
	tail.reply("a3", "a2", "Continue the follow-up", 5)
	appendLines(t, f.Path, tail)
	if restored := refreshTurnSnapshot(t, f); restored.Turn == nil || restored.Turn.ID != before.Turn.ID {
		t.Fatalf("revocation did not restore the turn: %+v", restored.Turn)
	}
}

func TestTurnSnapshotRebuildsWhenABranchReplacesTheSameNumberOfItems(t *testing.T) {
	t.Parallel()
	var head, tail tline
	head.user("u1", "", "An example request", 1)
	head.reply("a1", "u1", "An example answer", 2)
	head.user("u2", "a1", "An abandoned request", 3)
	head.reply("a2", "u2", "An abandoned answer", 4)
	f := NewParsedFile(writeLines(t, &head), Sources{Agent: "claude"})
	before := refreshTurnSnapshot(t, f)
	n := len(f.items)

	tail.user("u3", "a1", "A replacement request", 5)
	tail.reply("a3", "u3", "A replacement answer", 6)
	appendLines(t, f.Path, &tail)
	after := refreshTurnSnapshot(t, f)
	if len(f.items) != n || before.Turn == nil || after.Turn == nil || after.Turn.ID == before.Turn.ID {
		t.Fatalf("expected a different turn with the same item count: items=%d -> %d, turn=%+v -> %+v", n, len(f.items), before.Turn, after.Turn)
	}
}

func TestTurnSnapshotRebuildsWhenPagingAddsOlderPlanItems(t *testing.T) {
	window := windowBytes
	t.Cleanup(func() { windowBytes = window })
	windowBytes = 4096
	var l tline
	var plan planLines
	now := time.Unix(1, 0).UTC()
	l.user("initial", "", "An earlier request", 1)
	l.add(plan.call("plan", "TodoWrite", todos(todo("Check input", "in_progress", "")), now))
	l.add(plan.result("plan", "Plan updated", false, now.Add(time.Second)))
	pad := fmt.Sprintf(`{"type":"file-history-snapshot","snapshot":{"pad":%q}}`, strings.Repeat("x", 2000))
	for range 4 {
		l.add(pad)
	}
	l.user("recent", "", "A recent request", 10)
	for range 3 {
		l.add(pad)
	}
	f := NewParsedFile(writeLines(t, &l), Sources{Agent: "claude"})
	before := refreshTurnSnapshot(t, f)
	if f.base == 0 || before.Plan != nil {
		t.Fatalf("cold snapshot did not start at the tail: base=%d, plan=%+v", f.base, before.Plan)
	}
	f.Page(0, 1000)
	if after := assertTurnSnapshot(t, f); after.Plan == nil || after.Plan.Current != "Check input" {
		t.Fatalf("prepending older items lost the plan: %+v", after.Plan)
	}
}

func closedTurnPayload(turn string) string {
	return fmt.Sprintf(`{"type":"task_complete","turn_id":%q,"duration_ms":480}`, turn)
}

func TestTurnSnapshotRebuildsAcrossIndexedMigrationAndReplacement(t *testing.T) {
	t.Parallel()
	head := &tline{}
	head.user("u1", "", "An example request", 1)
	f := NewParsedFile(writeLines(t, head), Sources{Agent: "auto"})
	original := refreshTurnSnapshot(t, f)
	record := func(turn string) CodexRecord {
		return CodexRecord{Type: "event_msg", Payload: []byte(closedTurnPayload(turn))}
	}
	revision := "initial"
	records := []CodexRecord{record("indexed-original")}
	err := f.BindIndexed("fixture:turn", IndexedSource{
		Revision: func() string { return revision },
		Read:     func() ([]CodexRecord, error) { return records, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if pending := assertTurnSnapshot(t, f); !reflect.DeepEqual(pending, turnmodel.Snapshot{}) {
		t.Fatalf("migration kept the rollout snapshot: %+v", pending)
	}
	before := refreshTurnSnapshot(t, f)
	if original.Turn == nil || before.Turn == nil || before.Turn.ID == original.Turn.ID {
		t.Fatalf("indexed turn missing after migration: %+v", before.Turn)
	}

	reducer := f.turns.reducer
	revision = "append"
	records = append(records, record("indexed-append"))
	appended := refreshTurnSnapshot(t, f)
	if f.turns.reducer != reducer || appended.Turn == nil || appended.Turn.ID == before.Turn.ID {
		t.Fatalf("indexed append did not advance the existing reducer: %+v", appended.Turn)
	}

	revision = "replacement"
	records[0] = record("indexed-replacement")
	refreshTurnSnapshot(t, f)
	if f.turns.reducer == reducer {
		t.Fatal("same-count replacement reused the indexed prefix")
	}
}

func TestTurnSnapshotRebuildsAcrossFileReplacement(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{".jsonl", ".jsonl.zst"} {
		t.Run(suffix, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "example"+suffix)
			write := func(turn string, at time.Time) {
				t.Helper()
				line := []byte(`{"type":"event_msg","payload":` + closedTurnPayload(turn) + "}\n")
				if suffix == ".jsonl.zst" {
					encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
					if err != nil {
						t.Fatal(err)
					}
					line = encoder.EncodeAll(line, nil)
					_ = encoder.Close()
				}
				if err := os.WriteFile(path, line, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, at, at); err != nil {
					t.Fatal(err)
				}
			}
			write("first", time.Unix(10, 0))
			f := NewParsedFile(path, Sources{Agent: "codex"})
			before := refreshTurnSnapshot(t, f)
			write("other", time.Unix(20, 0))
			if _, _, err := f.RefreshExportSpan(); err != nil {
				t.Fatal(err)
			}
			if after := assertTurnSnapshot(t, f); before.Turn == nil || after.Turn == nil || before.Turn.ID == after.Turn.ID {
				t.Fatalf("replacement retained the original turn: before=%+v after=%+v", before.Turn, after.Turn)
			}
		})
	}
}
