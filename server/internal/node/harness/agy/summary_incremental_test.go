package agy

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSummaryResumesAtCompleteRecords(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	r := New(Dependencies{})
	input := agyParseLine(0, "USER_INPUT", "DONE", stamp, "Schedule sample")
	call := `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-01T00:00:00Z","tool_calls":[{"name":"schedule","args":{"Prompt":"Sample","DurationSeconds":10}}]}` + "\n"
	result := agyParseLine(2, "GENERIC", "RUNNING", stamp, taskPrefix+" "+ref.Conversation+"/task-2")
	path := writeFixture(t, ref, TranscriptPath, input+call+result[:len(result)/2])
	summary := func(reader *Reader) *Projection {
		t.Helper()
		p, err := reader.Summary(ref)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := summary(r)
	firstTimers := slices.Clone(first.row.Timers)
	cursor := r.summaryRow(ref)
	if cursor.full.length != int64(len(input+call)) || len(cursor.projection.items) != 1 {
		t.Fatal("summary retained more than its complete cursor and revisable item")
	}
	appendFixture(t, path, result[len(result)/2:])
	got := summary(r)
	if !cursor.full.appendLease.Load() || r.summaryRow(ref).projection.appendDelta.previousRevision != first.rev {
		t.Fatal("append did not resume both the native cursor and the summary reduction")
	}
	appendFixture(t, path, strings.TrimSuffix(agyParseLine(3, "PLANNER_RESPONSE", "DONE", stamp, "Done"), "\n"))
	partial := summary(r)
	if !reflect.DeepEqual(partial.row, got.row) {
		t.Fatal("an incomplete record changed the row")
	}
	appendFixture(t, path, "\n")
	got, want := summary(r), summary(New(Dependencies{}))
	var gotRow, wantRow proto.Session
	got.Apply(&gotRow, true)
	want.Apply(&wantRow, true)
	wantRow.Rev = gotRow.Rev // The incremental reader can advance the revision within a filesystem clock tick.
	if !reflect.DeepEqual(gotRow, wantRow) {
		t.Fatalf("incremental row differs from cold row: %+v vs %+v", gotRow, wantRow)
	}
	if got.LastText() != "Done" || got.rev <= first.rev || !reflect.DeepEqual(first.row.Timers, firstTimers) {
		t.Fatal("the append did not publish the new text or changed the earlier summary")
	}
}

func BenchmarkSummaryAppend(b *testing.B) {
	ref := Ref{b.TempDir(), agyTestID}
	input := agyParseLine(0, "USER_INPUT", "DONE", stamp, strings.Repeat("x", 2<<20))
	path := writeFixture(b, ref, TranscriptPath, input)
	r := New(Dependencies{})
	if _, err := r.Summary(ref); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for i := 1; b.Loop(); i++ {
		appendFixture(b, path, agyParseLine(i, "PLANNER_RESPONSE", "DONE", stamp, "A new answer"))
		if _, err := r.Summary(ref); err != nil {
			b.Fatal(err)
		}
	}
}
