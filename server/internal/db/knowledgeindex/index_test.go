package knowledgeindex

import (
	"errors"
	"path/filepath"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestIndexWALAndIncrementalPages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	i, err := Open(ctx, filepath.Join(t.TempDir(), "projection.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer i.Close()
	var mode string
	if err := i.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("mode %q %v", mode, err)
	}
	if err := i.Snapshot(ctx, func(tx *Tx) error {
		if name, vocabulary, err := tx.Generation(ctx); err != nil || name != "" || vocabulary != nil {
			t.Fatalf("generation of an empty index: %q %q %v", name, vocabulary, err)
		}
		holds := func(want string) {
			t.Helper()
			got := ""
			if err := tx.Pages(ctx, func(raw []byte) error { got += string(raw); return nil }); err != nil || got != want {
				t.Fatalf("pages %q %v, want %q", got, err, want)
			}
		}
		for _, body := range []string{"one", "two"} {
			if err := tx.Update(ctx, []Document{{Path: "page", Stamp: body, Page: []byte(body)}}, nil); err != nil {
				t.Fatal(err)
			}
			holds(body)
		}
		if err := tx.Update(ctx, nil, []string{"page"}); err != nil {
			t.Fatal(err)
		}
		holds("")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotFencesCompetingReconciliationAndRollsBack(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "projection.db")
	ctx := t.Context()
	first, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	other, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	// Fail an overlapping reservation immediately rather than depending on a timer.
	if _, err = other.db.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	doc := func(word string) Document {
		return Document{Path: "a", Page: []byte(word), Stamp: word}
	}
	if err = first.Snapshot(ctx, func(tx *Tx) error { return tx.Update(ctx, []Document{doc("before")}, nil) }); err != nil {
		t.Fatal(err)
	}
	check := func(tx *Tx, word string) error {
		stamps, err := tx.Stamps(ctx)
		if err != nil {
			return err
		}
		var text string
		if err = tx.Pages(ctx, func(raw []byte) error { text = string(raw); return nil }); err != nil {
			return err
		}
		if stamps["a"] != word || text != word {
			t.Fatalf("mixed snapshot for %s: %v %s", word, stamps, text)
		}
		return nil
	}
	abort := errors.New("rollback after the update")
	err = first.Snapshot(ctx, func(tx *Tx) error {
		if err := check(tx, "before"); err != nil {
			return err
		}
		if err := tx.Update(ctx, []Document{doc("provisional")}, nil); err != nil {
			return err
		}
		var stamp string
		if err := other.db.QueryRowContext(ctx, "SELECT stamp FROM documents WHERE path='a'").Scan(&stamp); err != nil {
			return err
		}
		if stamp != "before" {
			t.Fatal("WAL exposed an uncommitted stamp")
		}
		err := other.Snapshot(ctx, func(*Tx) error { t.Fatal("second writer entered the snapshot"); return nil })
		var busy *sqlite.Error
		if !errors.As(err, &busy) || busy.Code() != sqlite3.SQLITE_BUSY {
			t.Fatalf("expected SQLITE_BUSY, got %v", err)
		}
		if err := check(tx, "provisional"); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatalf("rollback: %v", err)
	}
	if err = other.Snapshot(ctx, func(tx *Tx) error { return check(tx, "before") }); err != nil {
		t.Fatal(err)
	}
}

func TestViewReadsTheCommittedGenerationBesideAnOpenWriter(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "projection.db")
	ctx := t.Context()
	if reader, err := OpenReader(ctx, file); err != nil || reader != nil {
		t.Fatalf("an index never built: %v %v", reader, err)
	}
	writer, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	doc := func(word string) []Document {
		return []Document{{Path: "a", Page: []byte(word), Stamp: word}}
	}
	if err := writer.Snapshot(ctx, func(tx *Tx) error {
		return errors.Join(tx.Update(ctx, doc("before"), nil), tx.SetGeneration(ctx, "before", []byte("{}")))
	}); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReader(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	read := func(want string) {
		t.Helper()
		if err := reader.View(ctx, func(tx *Tx) error {
			stamps, err := tx.Stamps(ctx)
			if err != nil {
				return err
			}
			name, _, err := tx.Generation(ctx)
			if err != nil || stamps["a"] != want || name != want {
				t.Errorf("view: %v %q, want %s", stamps, name, want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Snapshot(ctx, func(tx *Tx) error {
		if err := tx.Update(ctx, doc("after"), nil); err != nil {
			return err
		}
		if err := tx.SetGeneration(ctx, "after", []byte("{}")); err != nil {
			return err
		}
		read("before") // the writer is reserved and has written, and the view neither waits nor sees it
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read("after")
	if err := reader.View(ctx, func(tx *Tx) error { return tx.Restamp(ctx, "a", "changed") }); err == nil {
		t.Fatal("a view wrote")
	}
}
