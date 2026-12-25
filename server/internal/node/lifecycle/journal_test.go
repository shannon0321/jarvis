package lifecycle

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func TestLifecycleShortTurnSurvivesRestartUntilCommitted(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.json")
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	now := func() time.Time { return at }
	q, err := New(path, now)
	if err != nil {
		t.Fatal(err)
	}
	hook := func(event, attempt, prompt string) {
		t.Helper()
		if err := q.Hook("agent-1", event, attempt, prompt, 23, "process-start"); err != nil {
			t.Fatal(err)
		}
	}
	hook("SessionStart", "start-attempt", "")
	hook("UserPromptSubmit", "prompt-attempt", "opaque-runtime-prompt-id")
	at = at.Add(time.Millisecond)
	hook("Stop", "stop-attempt", "")
	hook("Stop", "stop-attempt", "")
	first, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil || len(first.Events) != 3 {
		t.Fatalf("short turn batch: %+v: %v", first, err)
	}
	if first.Events[1].Turn != first.Events[2].Turn || first.Events[2].DurationMS != 1 {
		t.Fatalf("short turn association missing: %+v", first.Events)
	}
	q, err = New(path, now)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil || first.Stream != replay.Stream || !slices.Equal(first.Events, replay.Events) {
		t.Fatalf("unacknowledged observations were lost: %+v: %v", replay, err)
	}
	ack := proto.LifecycleBatchRequest{Stream: replay.Stream, After: 3}
	rest, err := q.Read(ack)
	if err != nil || rest.First != 4 || len(rest.Events) != 0 {
		t.Fatalf("acknowledgement was not cumulative: %+v: %v", rest, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "opaque-runtime-prompt-id") {
		t.Fatalf("journal contains raw runtime prompt identifier: %v", err)
	}
}

func TestLifecycleOverflowExposesDroppedRangeAndHistoryReplacement(t *testing.T) {
	t.Parallel()
	now := time.Now
	q, err := New(filepath.Join(t.TempDir(), "journal.json"), now)
	if err != nil {
		t.Fatal(err)
	}
	events := make([]proto.LifecycleObservation, capacity+3)
	for i := range events {
		events[i] = proto.LifecycleObservation{Session: "agent", Source: "hook", Kind: proto.LifecycleTurnStarted,
			Ref: proto.LifecycleRef(strconv.Itoa(i)), At: now()}
	}
	if err := q.Append(events...); err != nil {
		t.Fatal(err)
	}
	b, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil || b.First != 4 || len(b.Events) != proto.LifecycleBatchSize || b.Events[0].Ref != events[3].Ref {
		t.Fatalf("dropped range is hidden: first=%d size=%d err=%v", b.First, len(b.Events), err)
	}
	if err := q.Transcript("agent", nil, transcript.Span{History: "first"}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := q.Transcript("agent", nil, transcript.Span{History: "second"}, false, false); err != nil {
		t.Fatal(err)
	}
	e := q.state.Events[len(q.state.Events)-1]
	if e.Kind != proto.LifecycleGap || e.Outcome != "history_changed" {
		t.Fatalf("history replacement went unmarked: %+v", e)
	}
}

func TestLifecycleInventoryBurstPreservesCriticalEvents(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.json")
	q, err := New(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	var critical []proto.LifecycleObservation
	for _, kind := range []string{proto.LifecycleTurnStarted, proto.LifecycleTurnFinished, proto.LifecycleTurnFailed, proto.LifecycleBackgroundEnded} {
		critical = append(critical, proto.LifecycleObservation{Session: "s", Source: "hook", Kind: kind, Ref: proto.LifecycleRef(kind), At: time.Now().UTC()})
	}
	if err := q.Append(critical...); err != nil {
		t.Fatal(err)
	}
	first, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	burst := make([]proto.LifecycleObservation, capacity+10)
	for i := range burst {
		burst[i] = proto.LifecycleObservation{Session: "s", Source: "inventory", Kind: proto.LifecycleBackgroundStarted, Ref: proto.LifecycleRef(strconv.Itoa(i)), At: time.Now()}
	}
	if err := q.Append(burst...); err != nil {
		t.Fatal(err)
	}
	if err := q.Append(critical[0]); err != nil {
		t.Fatal(err)
	}
	if p, ok := q.TakePressure(); !ok || p.Peak != inventoryLimit || p.Depth != inventoryLimit ||
		p.Coalesced != 1 || p.Dropped != len(burst)+len(critical)-inventoryLimit {
		t.Fatalf("pressure: %+v, reported=%v", p, ok)
	}
	if _, ok := q.TakePressure(); ok {
		t.Fatal("reported pressure twice in the same minute")
	}
	q, err = New(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil || replay.Stream != first.Stream || replay.First != 1 || len(replay.Events) < len(critical) || !slices.Equal(replay.Events[:len(critical)], critical) {
		t.Fatalf("critical prefix displaced: first=%d size=%d err=%v", replay.First, len(replay.Events), err)
	}
}

func TestLifecycleFullJournalCompactsOnlyUnpublishedInventory(t *testing.T) {
	t.Parallel()
	q, err := New(filepath.Join(t.TempDir(), "journal.json"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	in := make([]proto.LifecycleObservation, capacity)
	for i := range in {
		in[i] = proto.LifecycleObservation{Session: "s", Source: "codex", Kind: proto.LifecycleTurnFinished, Ref: proto.LifecycleRef(strconv.Itoa(i)), At: time.Now()}
	}
	for _, i := range []int{1, proto.LifecycleBatchSize} {
		in[i].Kind, in[i].Source = proto.LifecycleSessionStarted, "inventory"
	}
	if err := q.Append(in...); err != nil {
		t.Fatal(err)
	}
	first, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	submit := proto.LifecycleObservation{Session: "s", Source: "hook", Kind: proto.LifecycleTurnStarted, Ref: proto.LifecycleRef("submit"), At: time.Now()}
	if err := q.Append(submit); err != nil {
		t.Fatal(err)
	}
	replay, err := q.Read(proto.LifecycleBatchRequest{})
	if err != nil || replay.First != first.First || !slices.Equal(first.Events, replay.Events) || q.state.Events[capacity-1] != submit {
		t.Fatal("reindexed a published position or lost the user input", err)
	}
	next, err := q.Read(proto.LifecycleBatchRequest{Stream: first.Stream, After: proto.LifecycleBatchSize})
	if err != nil || next.First != proto.LifecycleBatchSize+1 || next.Events[0] != in[proto.LifecycleBatchSize+1] {
		t.Fatal("acknowledgement skipped a critical event", err)
	}
}
