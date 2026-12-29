package transcript

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func inputWindow(t *testing.T) {
	t.Helper()
	old := windowBytes
	windowBytes = 512
	t.Cleanup(func() { windowBytes = old })
}

func inputPadding(l *tline) {
	for i := range 6 {
		l.add(fmt.Sprintf(`{"type":"file-history-snapshot","messageId":"pad-%d","snapshot":{"pad":%q}}`, i, strings.Repeat("x", 400)))
	}
}

func appendInputLines(t *testing.T, path, records string) {
	t.Helper()
	fh, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fh.WriteString(records)
	closeErr := fh.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("append=%v close=%v", err, closeErr)
	}
}

func requireInputPositions(t *testing.T, f *File, want ...proto.UserInputPosition) proto.UserInputIndex {
	t.Helper()
	got, err := f.UserInputs(context.Background())
	if err != nil || got.Total != len(want) || !reflect.DeepEqual(got.Inputs, want) || got.History != f.End().History {
		t.Fatalf("UserInputs = %+v, %v; want %v at %q", got, err, want, f.End().History)
	}
	return got
}

func TestColdUserInputsDiscoversBranchesWithoutLoadingOlderItems(t *testing.T) {
	inputWindow(t)
	l := &tline{}
	l.user("first", "", "First question", 1)
	l.reply("reply", "first", "First answer", 2)
	l.turnEnd("end", "reply", 3)
	l.user("discarded", "end", "Question to replace", 4)
	l.reply("discarded-reply", "discarded", "Answer to replace", 5)
	inputPadding(l)
	l.user("current", "end", "Replacement question", 6)
	l.reply("current-reply", "current", "Replacement answer", 7)
	path := writeLines(t, l)
	f := NewFile(path)
	if _, err := f.Refresh(); err != nil || f.base == 0 {
		t.Fatalf("cold base=%d, err=%v", f.base, err)
	}
	base, oldHistory := f.base, f.End().History
	first := proto.UserInputPosition{ID: "first#0", Seq: 1, Preview: "First question"}
	current := proto.UserInputPosition{ID: "current#0", Seq: 12, Preview: "Replacement question"}
	got := requireInputPositions(t, f, first, current)
	if f.base != base || got.History == oldHistory {
		t.Fatalf("base=%d (was %d), history=%q (was %q)", f.base, base, got.History, oldHistory)
	}
	got.Inputs[0] = proto.UserInputPosition{}
	requireInputPositions(t, f, first, current)

	next := &tline{}
	next.user("next", "end", "Second replacement", 8)
	appendInputLines(t, path, next.b.String())
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	last := proto.UserInputPosition{ID: "next#0", Seq: 14, Preview: "Second replacement"}
	requireInputPositions(t, f, first, last)
	older, _, _ := f.After(0, 100)
	if got := UserInputPositions(older); !reflect.DeepEqual(got, []proto.UserInputPosition{first, last}) {
		t.Fatalf("paged input positions = %v", got)
	}
	if _, ok := f.RewoundAt("next"); !ok {
		t.Fatal("could not rewind indexed branch")
	}
	requireInputPositions(t, f, first)
	resumed := &tline{}
	resumed.reply("next-reply", "next", "Claude kept working", 9)
	appendInputLines(t, path, resumed.b.String())
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	requireInputPositions(t, f, first, last)
}

func TestUserInputScanSharesColdReplayAndCatchesUpWhilePaging(t *testing.T) {
	inputWindow(t)
	l := &tline{}
	l.user("u0", "", "First question", 1)
	inputPadding(l)
	l.user("tail", "u0", "Latest question", 2)
	path := writeLines(t, l)
	probe := &inputScanProbe{start: make(chan struct{}), resume: make(chan struct{})}
	f := NewParsedFile(path, Sources{Claude: probe})
	if _, err := f.Refresh(); err != nil || f.base == 0 {
		t.Fatalf("cold base=%d, err=%v", f.base, err)
	}
	probe.armed.Store(true)
	defer func() {
		select {
		case <-probe.resume:
		default:
			close(probe.resume)
		}
	}()
	cancelled := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, err := f.UserInputs(ctx)
		cancelled <- err
	}()
	<-probe.start
	if !f.mu.TryLock() {
		t.Fatal("the replay holds File.mu")
	}
	f.mu.Unlock()
	if items, _, _ := f.Page(0, 1); len(items) == 0 {
		t.Fatal("recent page unavailable during replay")
	}
	cancel()
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller = %v", err)
	}

	next := &tline{}
	next.user("next", "tail", "Appended question", 3)
	appendInputLines(t, path, next.b.String())
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	close(probe.resume)
	requireInputPositions(t, f, proto.UserInputPosition{ID: "u0#0", Seq: 1, Preview: "First question"},
		proto.UserInputPosition{ID: "tail#0", Seq: 8, Preview: "Latest question"}, proto.UserInputPosition{ID: "next#0", Seq: 9, Preview: "Appended question"})
	if got := probe.full.Load(); got != 1 {
		t.Fatalf("cold replay traversed the prefix %d times", got)
	}
}

func TestFullMetaSharesReplayAndCatchesUpOnConcurrentRefresh(t *testing.T) {
	inputWindow(t)
	l := &tline{}
	l.user("u0", "", "Opening question", 1)
	inputPadding(l)
	l.user("tail", "u0", "Latest question", 2)
	path := writeLines(t, l)
	probe := &inputScanProbe{start: make(chan struct{}), resume: make(chan struct{})}
	f := NewParsedFile(path, Sources{Claude: probe})
	if _, err := f.Refresh(); err != nil || !f.partialMeta {
		t.Fatalf("partial=%v, err=%v", f.partialMeta, err)
	}
	probe.armed.Store(true)
	const callers = 8
	results := make(chan Meta, callers)
	go func() { results <- f.Meta() }()
	<-probe.start
	next := &tline{}
	next.user("next", "tail", "Appended question", 3)
	appendInputLines(t, path, next.b.String())
	err := func() error {
		if !f.mu.TryLock() {
			return errors.New("the metadata replay holds File.mu")
		}
		f.mu.Unlock()
		_, err := f.Refresh()
		return err
	}()
	for range callers - 1 {
		go func() { results <- f.Meta() }()
	}
	close(probe.resume)
	if err != nil {
		t.Fatal(err)
	}
	for range callers {
		if meta := <-results; meta.FirstUser != "Opening question" || meta.Turns != 3 {
			t.Fatalf("metadata first=%q turns=%d, want opening question and 3", meta.FirstUser, meta.Turns)
		}
	}
	if got := probe.full.Load(); got != 1 {
		t.Fatalf("metadata replay traversed the prefix %d times", got)
	}
}

func TestCachedUserInputsRejectSameSizeRewriteUntilStrictRefresh(t *testing.T) {
	l := &tline{}
	l.user("first", "", "First question", 1)
	path := writeLines(t, l)
	f := NewFile(path)
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	old := requireInputPositions(t, f, proto.UserInputPosition{ID: "first#0", Seq: 1, Preview: "First question"})
	rewrite := strings.Replace(l.b.String(), "first", "other", 1)
	if err := os.WriteFile(path, []byte(rewrite), 0600); err != nil {
		t.Fatal(err)
	}
	mtime := f.readMtime.Add(2 * time.Second)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UserInputs(context.Background()); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("a stale revision returned %v", err)
	}
	if _, _, err := f.RefreshExportSpan(); err != nil {
		t.Fatal(err)
	}
	got := requireInputPositions(t, f, proto.UserInputPosition{ID: "other#0", Seq: 1, Preview: "First question"})
	if got.History == old.History {
		t.Fatalf("same-size replacement kept history %q", got.History)
	}
}

func TestUserInputsFollowsIndexedMigrationAndRevision(t *testing.T) {
	l := &tline{}
	l.user("first", "", "Rollout question", 1)
	f := NewFile(writeLines(t, l))
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	first := requireInputPositions(t, f, proto.UserInputPosition{ID: "first#0", Seq: 1, Preview: "Rollout question"})
	record := func(text string) CodexRecord {
		return CodexRecord{Type: "event_msg", Payload: []byte(fmt.Sprintf(
			`{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":%q}]}}`, text))}
	}
	records := []CodexRecord{record("First indexed question")}
	revision := "one"
	source := IndexedSource{Revision: func() string { return revision }, Read: func() ([]CodexRecord, error) { return records, nil }}
	if err := f.BindIndexed("fixture:input-migration", source); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	index, err := f.UserInputs(context.Background())
	if err != nil || index.Total != 1 || index.History == first.History || index.Inputs[0].Seq != 1 {
		t.Fatalf("migrated index %+v, %v", index, err)
	}

	revision = "two"
	records = append(records, record("Second indexed question"))
	if _, err := f.UserInputs(context.Background()); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("a stale indexed revision returned %v", err)
	}
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	appended, err := f.UserInputs(context.Background())
	if err != nil || appended.Total != 2 || appended.History != index.History || appended.Inputs[1].Seq != 2 {
		t.Fatalf("appended index %+v, %v", appended, err)
	}

	revision = "rewritten"
	records = []CodexRecord{record("Replacement indexed question")}
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	replaced, err := f.UserInputs(context.Background())
	if err != nil || replaced.Total != 1 || replaced.History == appended.History {
		t.Fatalf("replaced index %+v, %v", replaced, err)
	}
}
