package managerstore

import (
	"github.com/shannon0321/jarvis/server/internal/db"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestAKnowledgeReadIsOnePageASessionAndExpires(t *testing.T) {
	ctx := t.Context()
	store, err := openSets(ctx, dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	at := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, read := range []struct {
		session, page string
		at            time.Time
	}{
		{"old", "knowledge/a.md", at.Add(-61 * 24 * time.Hour)},
		{"conv", "knowledge/a.md", at},
		{"conv", "knowledge/a.md", at.Add(time.Hour)},
		{"conv", "knowledge/b.md", at.Add(2 * time.Hour)},
	} {
		if err := store.PutKnowledgeRead(ctx, "box", read.session, read.page, read.at); err != nil {
			t.Fatal(err)
		}
	}
	var rows, kept int
	var latest time.Time
	if err := store.QueryRow(ctx, `SELECT (SELECT count(*) FROM knowledge_reads), (SELECT count(*) FROM knowledge_reads WHERE session_id = 'old'),
		(SELECT read_at FROM knowledge_reads WHERE page = 'knowledge/a.md')`).Scan(&rows, &kept, &latest); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || kept != 0 || !latest.Equal(at.Add(time.Hour)) {
		t.Fatalf("rows %d, old %d, latest %v", rows, kept, latest)
	}
}

func TestWhatASessionWasToldIsReplacedAndExpires(t *testing.T) {
	ctx := t.Context()
	store, err := openSets(ctx, dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	at := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, put := range []struct {
		session, told string
		at            time.Time
	}{
		{"box/old", "{}", at.Add(-61 * 24 * time.Hour)},
		{"box/conv", `{"lost":true}`, at},
		{"box/conv", `{"repos":["repo:persona"]}`, at.Add(time.Hour)},
	} {
		if err := store.PutKnowledgeTold(ctx, put.session, []byte(put.told), put.at); err != nil {
			t.Fatal(err)
		}
	}
	for session, want := range map[string]string{"box/old": "", "box/conv": `{"repos":["repo:persona"]}`, "box/none": ""} {
		if got, err := store.KnowledgeTold(ctx, session); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", session, got, err)
		}
	}
}

func TestTheOwnersTypedWordsAreKeptForAWeek(t *testing.T) {
	ctx := t.Context()
	store, err := openSets(ctx, dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	at := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	for _, said := range []struct {
		words string
		at    time.Time
	}{{"too old", at.Add(-9 * 24 * time.Hour)}, {"earlier", at.Add(-time.Hour)}, {"later", at}} {
		if err := store.PutOwnerWords(ctx, said.words, said.at); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.OwnerWordsSince(ctx, at.Add(-7*24*time.Hour))
	if err != nil || !slices.Equal(got, []string{"later", "earlier"}) {
		t.Fatalf("%q, %v", got, err)
	}
	var kept int
	if err := store.QueryRow(ctx, `SELECT count(*) FROM knowledge_owner_words`).Scan(&kept); err != nil || kept != 2 {
		t.Fatalf("kept %d, %v", kept, err)
	}
}

func TestKnowledgeReadsWithToldSinceAndBySession(t *testing.T) {
	ctx := t.Context()
	store, err := openSets(ctx, dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	if err := store.PutKnowledgeTold(ctx, "box/w1", []byte(`{"repos":["repo:persona"]}`), now); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		machine, session, page string
		at                     time.Time
	}{
		{"box", "old", "knowledge/old.md", now.Add(-40 * 24 * time.Hour)},
		{"box", "w1", "knowledge/a.md", now.Add(-2 * time.Hour)},
		{"box", "w1", "knowledge/b.md", now.Add(-time.Hour)},
		{"server", "main", "knowledge/m.md", now.Add(-30 * time.Minute)},
	} {
		if err := store.PutKnowledgeRead(ctx, r.machine, r.session, r.page, r.at); err != nil {
			t.Fatal(err)
		}
	}
	recent, err := store.KnowledgeReadsWithToldSince(ctx, now.Add(-30*24*time.Hour))
	if err != nil || len(recent) != 3 {
		t.Fatalf("recent = %+v, err=%v", recent, err)
	}
	byPage := map[string]KnowledgeReadWithTold{}
	for _, r := range recent {
		byPage[r.Page] = r
	}
	if string(byPage["knowledge/a.md"].Told) != `{"repos":["repo:persona"]}` || len(byPage["knowledge/m.md"].Told) != 0 {
		t.Fatalf("joined told mismatch: %+v", byPage)
	}
	sessionPages, err := store.KnowledgeReadsBySession(ctx, "box", "w1")
	if err != nil || !slices.Equal(sessionPages, []string{"knowledge/b.md", "knowledge/a.md"}) {
		t.Fatalf("sessionPages = %v, err=%v", sessionPages, err)
	}
}
