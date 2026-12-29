package rulefiles

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/pgjson"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type memStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memStore) Setting(_ context.Context, key string, out any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

// PutSetting applies the same JSON validation as the persistence store.
func (m *memStore) PutSetting(_ context.Context, key string, v any) error {
	raw, err := pgjson.Marshal(v)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[key] = raw
	return nil
}

// ended is the set of conversations the fake node no longer has, and quiet those whose cache is gone.
type ended struct {
	mu         sync.Mutex
	ids, quiet map[string]bool
}

func (e *ended) alive(_ context.Context, _, id string) (exists, cached bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.ids[id], !e.quiet[id]
}

func (e *ended) end(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ids == nil {
		e.ids = map[string]bool{}
	}
	e.ids[id] = true
}

func newBook(st *memStore, gone *ended) *Book {
	return New(Dependencies{Store: func() Store { return st }, Alive: gone.alive})
}

const machine, dir = "m1", "assistant"

var (
	before = Values{Notes: "I work on backend.", Language: "English", Fixed: true}
	after  = Values{Notes: "I work on the mobile app.", Language: "English", Fixed: true}
)

// write is a prepareSpaceIf: what the files say is what Render gave, noted by Wrote.
func write(b *Book, cur Values) Values {
	ctx := context.Background()
	v, _ := b.Render(ctx, machine, dir, cur)
	b.Wrote(ctx, machine, dir)
	return v
}

func TestNoConversationFollowsTheSettings(t *testing.T) {
	t.Parallel()
	b := newBook(&memStore{}, &ended{})
	if got := write(b, before); got != before {
		t.Fatalf("first write %+v", got)
	}
	if got := write(b, after); got != after {
		t.Fatalf("with no conversation the files follow the settings: %+v", got)
	}
}

func TestLiveConversationHoldsTheNotesFileAndGetsOneNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := newBook(&memStore{}, &ended{})
	write(b, before)
	if _, _, owed := b.Notice(ctx, machine, dir, "c1", before, false); owed {
		t.Fatal("nothing changed yet, nothing owed")
	}
	if got := write(b, after); got != before {
		t.Fatalf("live conversation rewrote the notes file: %+v", got)
	}
	text, receipt, owed := b.Notice(ctx, machine, dir, "c1", after, false)
	if !owed || receipt.ItemID != ReceiptID {
		t.Fatalf("owed %v receipt %+v", owed, receipt)
	}
	for _, want := range []string{`<persona-context kind="about-me">`, "I work on the mobile app.", "replaces the About me section", "</persona-context>"} {
		if !strings.Contains(text, want) {
			t.Errorf("block lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Answer in") {
		t.Errorf("the language did not change but the block names it:\n%s", text)
	}
	// Until the node confirms the message, the next one carries it again.
	if _, _, owed := b.Notice(ctx, machine, dir, "c1", after, false); !owed {
		t.Fatal("an undelivered block must be offered again")
	}
	if rest := b.Delivered(ctx, machine, "c1", []assistantwire.ViewErrorReceipt{receipt, {ItemID: "other", Digest: "x"}}); len(rest) != 1 || rest[0].ItemID != "other" {
		t.Fatalf("the other receipts must stay: %v", rest)
	}
	if _, _, owed := b.Notice(ctx, machine, dir, "c1", after, false); owed {
		t.Fatal("a delivered block is not repeated")
	}
	// A later change is owed again, as the new text.
	third := Values{Notes: "I work on infrastructure.", Language: "English", Fixed: true}
	if text, _, owed := b.Notice(ctx, machine, dir, "c1", third, false); !owed || !strings.Contains(text, "infrastructure") {
		t.Fatalf("a second change: %v %q", owed, text)
	}
}

func TestReplyLanguageIsTreatedTheSame(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := newBook(&memStore{}, &ended{})
	write(b, before)
	b.Notice(ctx, machine, dir, "c1", before, false)
	chinese := Values{Notes: before.Notes, Language: "Simplified Chinese", Fixed: true}
	if got := write(b, chinese); got != before {
		t.Fatalf("language change rewrote the files: %+v", got)
	}
	text, _, owed := b.Notice(ctx, machine, dir, "c1", chinese, false)
	if !owed || !strings.Contains(text, "Answer in Simplified Chinese.") || strings.Contains(text, "About the user") {
		t.Fatalf("owed %v:\n%s", owed, text)
	}
}

func TestCompactionAndStartCatchTheFilesUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	changed := Values{Notes: before.Notes, Language: "Simplified Chinese", Fixed: true}
	b := newBook(&memStore{}, &ended{})
	write(b, before)
	b.Notice(ctx, machine, dir, "c1", before, false)
	_, receipt, _ := b.Notice(ctx, machine, dir, "c1", changed, false)
	b.Delivered(ctx, machine, "c1", []assistantwire.ViewErrorReceipt{receipt})
	// Compacted: the message that tells it carries nothing, and the next write takes the settings.
	if _, _, owed := b.Notice(ctx, machine, dir, "c1", changed, true); owed {
		t.Fatal("the block was delivered before the compaction")
	}
	if got := write(b, changed); got != changed {
		t.Fatalf("after the compaction the files carry the new text: %+v", got)
	}
	if _, _, owed := b.Notice(ctx, machine, dir, "c1", changed, false); owed {
		t.Fatal("the block is not sent again after the files caught up")
	}
	// A change after that is held again.
	later := before
	if got := write(b, later); got != changed {
		t.Fatalf("held again: %+v", got)
	}
}

func TestAnotherConversationJoinsTheHoldInsteadOfEndingIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	changed := Values{Notes: before.Notes, Language: "Simplified Chinese", Fixed: true}
	gone := &ended{}
	b := newBook(&memStore{}, gone)
	write(b, before)
	b.Notice(ctx, machine, dir, "main", before, false)
	if got := write(b, changed); got != before {
		t.Fatalf("held: %+v", got)
	}
	// A scheduled run starts: it is written for like a refresh, gets the held files, and is owed the block once.
	if got := write(b, changed); got != before {
		t.Fatalf("a start under a live conversation must not rewrite: %+v", got)
	}
	text, receipt, owed := b.Notice(ctx, machine, dir, "run", changed, false)
	if !owed || !strings.Contains(text, "Answer in Simplified Chinese.") {
		t.Fatalf("the run is owed the block: %v", owed)
	}
	b.Delivered(ctx, machine, "run", []assistantwire.ViewErrorReceipt{receipt})
	if _, _, owed := b.Notice(ctx, machine, dir, "run", changed, false); owed {
		t.Fatal("once")
	}
	// The main conversation is compacted while the run lives: the run still holds the old files.
	b.Notice(ctx, machine, dir, "main", changed, true)
	if got := write(b, changed); got != before {
		t.Fatalf("the run still holds the old files: %+v", got)
	}
	// The run ends: everything left was compacted, so the files take the settings.
	gone.end("run")
	if got := write(b, changed); got != changed {
		t.Fatalf("all compacted or ended: %+v", got)
	}
}

func TestCompactionWithTheOtherAlreadyEndedRewrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	changed := Values{Notes: before.Notes, Language: "Simplified Chinese", Fixed: true}
	gone := &ended{}
	b := newBook(&memStore{}, gone)
	write(b, before)
	b.Notice(ctx, machine, dir, "main", before, false)
	b.Notice(ctx, machine, dir, "run", before, false)
	gone.end("run")
	write(b, changed) // prunes the run
	b.Notice(ctx, machine, dir, "main", changed, true)
	if got := write(b, changed); got != changed {
		t.Fatalf("%+v", got)
	}
}

func TestStartWithNoLiveConversationWritesTheNewFilesAtOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gone := &ended{}
	b := newBook(&memStore{}, gone)
	write(b, before)
	b.Notice(ctx, machine, dir, "main", before, false)
	gone.end("main")
	if got := write(b, after); got != after {
		t.Fatalf("%+v", got)
	}
}

func TestCompactionOwesTheUndeliveredBlockOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := newBook(&memStore{}, &ended{})
	write(b, before)
	b.Notice(ctx, machine, dir, "c1", before, false)
	if _, _, owed := b.Notice(ctx, machine, dir, "c1", after, true); !owed {
		t.Fatal("the message that reports the compaction still carries a block the conversation never got")
	}
	if got := write(b, after); got != after {
		t.Fatalf("%+v", got)
	}
}

func TestRestartKeepsTheHoldAndWhatWasTold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, gone := &memStore{}, &ended{}
	b := newBook(st, gone)
	write(b, before)
	b.Notice(ctx, machine, dir, "c1", before, false)
	_, receipt, _ := b.Notice(ctx, machine, dir, "c1", after, false)
	b.Delivered(ctx, machine, "c1", []assistantwire.ViewErrorReceipt{receipt})

	again := newBook(st, gone) // the manager restarted: its memory is empty
	if got := write(again, after); got != before {
		t.Fatalf("a restart broke the hold on disk notes: %+v", got)
	}
	if _, _, owed := again.Notice(ctx, machine, dir, "c1", after, false); owed {
		t.Fatal("a restart tells the conversation again")
	}
}

func TestEndedConversationNoLongerHoldsTheFiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	changed := Values{Notes: before.Notes, Language: "Simplified Chinese", Fixed: true}
	gone := &ended{}
	b := newBook(&memStore{}, gone)
	write(b, before)
	b.Notice(ctx, machine, dir, "c1", before, false)
	b.Notice(ctx, machine, dir, "c2", before, false)
	gone.end("c1")
	if got := write(b, changed); got != before {
		t.Fatalf("c2 still lives: %+v", got)
	}
	gone.end("c2")
	if got := write(b, changed); got != changed {
		t.Fatalf("no conversation lives: %+v", got)
	}
}

// A conversation nobody goes on with once kept the files as they were for good: only one with a cached context keeps
// them. The quiet one is not forgotten: it is told what changed when it goes on after all.
func TestAQuietConversationDoesNotHoldTheFilesAndIsToldWhenItGoesOn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	quiet := &ended{quiet: map[string]bool{}}
	b := newBook(&memStore{}, quiet)
	write(b, before)
	b.Notice(ctx, machine, dir, "main", before, false)
	b.Notice(ctx, machine, dir, "old", before, false)
	quiet.quiet["old"] = true
	if got := write(b, after); got != before {
		t.Fatalf("the main conversation still has its context cached: %+v", got)
	}
	quiet.quiet["main"] = true
	if got := write(b, after); got != after {
		t.Fatalf("nobody has the old files cached: %+v", got)
	}
	text, receipt, owed := b.Notice(ctx, machine, dir, "old", after, false)
	if !owed || !strings.Contains(text, after.Notes) {
		t.Fatalf("the quiet conversation went on without the change: %v %q", owed, text)
	}
	b.Delivered(ctx, machine, "old", []assistantwire.ViewErrorReceipt{receipt})
	if _, _, owed := b.Notice(ctx, machine, dir, "old", after, false); owed {
		t.Fatal("it was told twice")
	}
	if _, _, owed := b.Notice(ctx, machine, dir, "new", after, false); owed {
		t.Fatal("a conversation that starts now read the change in the files")
	}
}

// The next native segment of a conversation loads the files as it starts. They are written for it with what is true now,
// for the context that ends holds nothing, and it owes no block for what the segment before it had read. Until it has
// taken a turn the one before it can go on instead, which read the old files.
func TestTheNextSegmentReadsTheFilesAsTheyAreNow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, live := &memStore{}, &ended{quiet: map[string]bool{}}
	b := newBook(st, live)
	write(b, before)
	b.Notice(ctx, machine, dir, "main", before, false)
	live.quiet["main"] = true                            // its next segment is being prepared
	for _, book := range []*Book{b, newBook(st, live)} { // and after a restart of the manager
		if got := write(book, after); got != after {
			t.Fatalf("the files for the next segment say what the last one read: %+v", got)
		}
	}
	live.quiet["main"] = false
	text, receipt, owed := b.Notice(ctx, machine, dir, "main", after, false)
	if !owed || !strings.Contains(text, after.Notes) {
		t.Fatalf("the switch was refused, and the segment that goes on is not told: %v %q", owed, text)
	}
	b.Delivered(ctx, machine, "main", []assistantwire.ViewErrorReceipt{receipt})
	b.ContextLost(ctx, "main")
	if _, _, owed := b.Notice(ctx, machine, dir, "main", after, false); !owed {
		t.Fatal("a segment that lost the block counts on files it never read")
	}
	b.Reloaded(ctx, "other")
	if _, _, owed := b.Notice(ctx, machine, dir, "main", after, false); !owed {
		t.Fatal("another conversation's new segment counts for this one")
	}
	b.Reloaded(ctx, "main")
	if text, _, owed := b.Notice(ctx, machine, dir, "main", after, false); owed {
		t.Fatalf("the segment read it in the files and is told again: %q", text)
	}
	if got := write(b, before); got != after {
		t.Fatalf("the new segment does not hold what it read: %+v", got)
	}
}

// A compaction counts for the files as they were then. Once they are written again it says nothing: a conversation that
// has grown long since holds them, and is told of the next change.
func TestACompactionDoesNotCountForFilesWrittenSince(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	live := &ended{quiet: map[string]bool{}}
	b := newBook(&memStore{}, live)
	write(b, before)
	b.Notice(ctx, machine, dir, "main", before, false)
	b.Notice(ctx, machine, dir, "old", before, false)
	b.Notice(ctx, machine, dir, "main", before, true)
	live.quiet["main"], live.quiet["old"] = true, true
	write(b, after)
	_, receipt, _ := b.Notice(ctx, machine, dir, "main", after, false)
	b.Delivered(ctx, machine, "main", []assistantwire.ViewErrorReceipt{receipt})
	live.quiet["main"] = false
	live.end("old")
	third := Values{Notes: "The third notes."}
	if got := write(b, third); got != after {
		t.Fatalf("the hold ended with another conversation: %+v", got)
	}
	if text, _, owed := b.Notice(ctx, machine, dir, "main", third, false); !owed || !strings.Contains(text, third.Notes) {
		t.Fatalf("the change was never told: %v %q", owed, text)
	}
}

func TestOnlyALongContextInUseIsWorthKeepingCached(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		row  proto.Session
		want bool
	}{
		"long and just used":     {proto.Session{ContextTokens: 400_000, UpdatedAt: now.Add(-time.Minute)}, true},
		"long and quiet":         {proto.Session{ContextTokens: 400_000, UpdatedAt: now.Add(-2 * time.Hour)}, false},
		"long, at work for long": {proto.Session{ContextTokens: 400_000, UpdatedAt: now.Add(-2 * time.Hour), Status: proto.StatusWorking}, true},
		"short":                  {proto.Session{ContextTokens: 97_000, UpdatedAt: now}, false},
		"unknown size":           {proto.Session{UpdatedAt: now}, true},
		"nothing known":          {proto.Session{}, true},
	} {
		if got := Cached(tc.row, now); got != tc.want {
			t.Errorf("%s: cached=%v, want %v", name, got, tc.want)
		}
	}
}

func TestGivenIsPerDirectoryAndInMemory(t *testing.T) {
	t.Parallel()
	b := newBook(&memStore{}, &ended{})
	g := Given{MD: "a", Skills: "s"}
	if b.Given("k") == g {
		t.Fatal("nothing was given yet")
	}
	b.Remember("k", g)
	if b.Given("k") != g || b.Given("other") == g {
		t.Fatal("remembered per key")
	}
	b.Forget("k")
	b.Remember("j", g)
	b.ForgetAll()
	if b.Given("k") == g || b.Given("j") == g {
		t.Fatal("forgotten")
	}
}

func TestSkillDigests(t *testing.T) {
	t.Parallel()
	d, files := SkillDigests([]byte(`[{"name":"n","plugin":"p","digest":"d1"},{"name":"m","plugin":"p","digest":"d2","files":{"SKILL.md":"x"}}]`))
	if d != "p/n d1\np/m d2\n" || !files {
		t.Fatalf("%q %v", d, files)
	}
	if d, files := SkillDigests([]byte("null")); d != "" || files {
		t.Fatalf("%q %v", d, files)
	}
}

// logs collects what a book reports through Logf.
type logs struct {
	mu   sync.Mutex
	rows []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows = append(l.rows, fmt.Sprintf(format, args...))
}

func TestTheSavedBookIsAValidDocumentAndASecondBookReadsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, gone, l := &memStore{}, &ended{}, &logs{}
	b := New(Dependencies{Store: func() Store { return st }, Alive: gone.alive, Logf: l.logf})
	write(b, before)
	b.Notice(ctx, machine, dir, "c1", before, false)
	if len(l.rows) != 0 {
		t.Fatalf("the book could not be saved: %v", l.rows)
	}
	var doc []map[string]any
	if err := json.Unmarshal(st.data[settingKey], &doc); err != nil || len(doc) != 1 || doc[0]["machine"] != machine || doc[0]["dir"] != dir {
		t.Fatalf("the document is %s (%v)", st.data[settingKey], err)
	}

	again := New(Dependencies{Store: func() Store { return st }, Alive: gone.alive, Logf: l.logf})
	if got := write(again, after); got != before {
		t.Fatalf("a restart broke the hold on disk notes: %+v", got)
	}
	if len(l.rows) != 0 {
		t.Fatalf("the second book reported: %v", l.rows)
	}
}

func TestADocumentOfTheOldShapeIsReadWithoutAnError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, old := range []string{`{}`, `null`, `{"m1/assistant":{"kept":{"notes":"I work on backend."},"sessions":{"c1":{}}}}`} {
		st, l := &memStore{data: map[string][]byte{settingKey: []byte(old)}}, &logs{}
		b := New(Dependencies{Store: func() Store { return st }, Logf: l.logf})
		write(b, before)
		b.Notice(ctx, machine, dir, "c1", before, false)
		if len(l.rows) != 0 {
			t.Errorf("%s: reported %v", old, l.rows)
		}
	}
}

// After a compaction the files take the settings again. When that write fails, the conversation still holds the old
// ones: it is told the settings, and nothing is taken for written.
func TestAFailedRewriteAfterCompactionStillTellsTheConversation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := newBook(&memStore{}, &ended{})
	write(b, before)
	b.Notice(ctx, machine, dir, "main", before, false)
	b.Render(ctx, machine, dir, after) // the owner changed the notes, the write failed: no Wrote
	b.Notice(ctx, machine, dir, "main", after, true)
	b.Render(ctx, machine, dir, after) // and it fails again before the next message
	text, receipt, owed := b.Notice(ctx, machine, dir, "main", after, false)
	if !owed || !strings.Contains(text, after.Notes) {
		t.Fatalf("the conversation goes on with the old notes and is not told: %q %v", text, owed)
	}
	b.Delivered(ctx, machine, "main", []assistantwire.ViewErrorReceipt{receipt})
	if _, _, owed := b.Notice(ctx, machine, dir, "main", after, false); owed {
		t.Fatal("told twice")
	}
}

// The book stores one text, what the directory's files say. What a conversation loaded and was told are digests, and
// after a restart they still tell what it knows.
func TestOnlyTheFilesTextIsStored(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, quiet := &memStore{}, &ended{quiet: map[string]bool{}}
	b := newBook(st, quiet)
	stored := func(want, not Values) {
		t.Helper()
		raw := string(st.data[settingKey])
		if strings.Count(raw, want.Notes) != 1 || strings.Contains(raw, not.Notes) {
			t.Fatalf("stored %s, want %q once and %q not at all", raw, want.Notes, not.Notes)
		}
	}
	write(b, before)
	b.Notice(ctx, machine, dir, "c1", before, false)
	_, receipt, _ := b.Notice(ctx, machine, dir, "c1", after, false)
	b.Delivered(ctx, machine, "c1", []assistantwire.ViewErrorReceipt{receipt})
	stored(before, after) // told the new text while the files still say the old one
	quiet.quiet["c1"] = true
	write(b, after)
	stored(after, before) // the files caught up: what it loaded is the old text now

	b = newBook(st, quiet)
	if _, _, owed := b.Notice(ctx, machine, dir, "c1", after, false); owed {
		t.Fatal("told again after a restart")
	}
	b.ContextLost(ctx, "c1")
	if text, _, owed := b.Notice(ctx, machine, dir, "c1", after, false); !owed || !strings.Contains(text, after.Notes) {
		t.Fatalf("without the block it holds only what it loaded, and is not told: %v %q", owed, text)
	}
}

func TestLoadedDigestsKeepNotesAndLanguageIndependent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := &memStore{}
	gone := &ended{quiet: map[string]bool{"demo": true}}
	b := newBook(st, gone)
	write(b, before)
	b.Notice(ctx, machine, dir, "demo", before, false)
	newRules := Values{Notes: after.Notes, Language: "Simplified Chinese", Fixed: true}
	write(b, newRules)
	var rows []record
	if _, err := st.Setting(ctx, settingKey, &rows); err != nil {
		t.Fatal(err)
	}
	m := rows[0].Sessions["demo"]
	if m.Loaded == nil || *m.Loaded != *before.digests() {
		t.Fatalf("stored loaded rules: %+v", m)
	}
	b = newBook(st, gone)
	notesOnly := before
	notesOnly.Notes = after.Notes
	text, _, ok := b.Notice(ctx, machine, dir, "demo", notesOnly, false)
	if !ok || !strings.Contains(text, after.Notes) || strings.Contains(text, "Answer in English.") {
		t.Fatalf("notes delta: %q", text)
	}
	languageOnly := before
	languageOnly.Language = newRules.Language
	text, _, ok = b.Notice(ctx, machine, dir, "demo", languageOnly, false)
	if !ok || strings.Contains(text, before.Notes) || !strings.Contains(text, "Answer in Simplified Chinese.") {
		t.Fatalf("language delta: %q", text)
	}
}

func TestReleaseSessionDropsReplacedMainHold(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, live := &memStore{}, &ended{}
	b := newBook(st, live)
	write(b, before)
	b.Notice(ctx, machine, dir, "main-old", before, false)
	if got := write(b, after); got != before {
		t.Fatalf("live main-old should hold before: %+v", got)
	}
	b.ReleaseSession(ctx, "main-old")
	if got := write(b, after); got != after {
		t.Fatalf("after releasing replaced main, disk files should update to after: %+v", got)
	}
	if _, _, owed := b.Notice(ctx, machine, dir, "main-new", after, false); owed {
		t.Fatal("replacement main read current files from disk and should not receive a replacement notice")
	}
	// Survives restart without resurrecting the released hold.
	again := newBook(st, live)
	if got := write(again, after); got != after {
		t.Fatalf("after restart, released hold returned: %+v", got)
	}
}
