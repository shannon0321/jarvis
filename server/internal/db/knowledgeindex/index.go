// Package knowledgeindex owns a disposable derived index. Its records are
// reproducible from a Markdown checkout and never participate in app migrations.
package knowledgeindex

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type Index struct{ db *sql.DB }

type Document struct {
	Path, Stamp string
	Page        []byte
}

// writerBusyTimeout is how long one attempt to reserve the writer waits. Callers retry it, so their
// context and their own allowance bound the wait.
const writerBusyTimeout = 50

// Open opens the index for writing, creating it if needed.
func Open(ctx context.Context, file string) (*Index, error) {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	db, err := open(file, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	if err = prepare(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &Index{db: db}, nil
}

// OpenReader opens the index for View, or returns nil when it has not been built yet. It never
// creates or changes the file, so it never waits for a writer.
func OpenReader(ctx context.Context, file string) (*Index, error) {
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	// The timeout only covers WAL recovery after a crash: readers do not queue behind writers.
	db, err := open(file, "_pragma=busy_timeout(2000)&_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	var version int
	err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	if err == nil && version != 0 && version != 1 {
		err = errUnsupported
	}
	if err != nil || version == 0 {
		db.Close()
		return nil, err
	}
	return &Index{db: db}, nil
}

var errUnsupported = errors.New("unsupported knowledge index version")

func open(file, query string) (*sql.DB, error) {
	path := filepath.ToSlash(file)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: query}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func prepare(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != 0 && version != 1 {
		return errUnsupported
	}
	if version == 0 {
		if _, err := db.ExecContext(ctx, `BEGIN IMMEDIATE;
 CREATE TABLE IF NOT EXISTS documents (path TEXT PRIMARY KEY, stamp TEXT NOT NULL, page BLOB NOT NULL) STRICT, WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS generation (id INTEGER PRIMARY KEY CHECK (id=1), name TEXT NOT NULL, vocabulary BLOB NOT NULL) STRICT;
 PRAGMA user_version=1;
 COMMIT;`); err != nil {
			return err
		}
	}
	_, err := db.ExecContext(ctx, "PRAGMA busy_timeout="+strconv.Itoa(writerBusyTimeout))
	return err
}

// IsBusy reports that another connection holds what this one asked for.
func IsBusy(err error) bool {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return false
	}
	code := failure.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

func (i *Index) Close() error { return i.db.Close() }

// Tx pins checkout reconciliation and page reads to one generation.
type Tx struct{ tx *sql.Tx }

// Snapshot reserves the SQLite writer for one update of the index; IsBusy reports that another writer
// has it. Keep it through filesystem rollback even if the caller cancels the operation.
func (i *Index) Snapshot(ctx context.Context, use func(*Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := i.db.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = use(&Tx{tx}); err != nil {
		return err
	}
	return tx.Commit()
}

// View reads the last committed generation in a deferred transaction. It never reserves the writer,
// so it runs beside one.
func (i *Index) View(ctx context.Context, use func(*Tx) error) error {
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return use(&Tx{tx})
}

// Generation is what the caller named the checkout the pages were last brought up to, and the
// vocabulary they were tokenized with. Both are empty before the first update.
func (i *Tx) Generation(ctx context.Context) (name string, vocabulary []byte, err error) {
	err = i.tx.QueryRowContext(ctx, "SELECT name,vocabulary FROM generation WHERE id=1").Scan(&name, &vocabulary)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	return name, vocabulary, err
}

func (i *Tx) SetGeneration(ctx context.Context, name string, vocabulary []byte) error {
	_, err := i.tx.ExecContext(ctx, "INSERT OR REPLACE INTO generation(id,name,vocabulary) VALUES(1,?,?)", name, vocabulary)
	return err
}

// Restamp records that an indexed page is still current, without rewriting it.
func (i *Tx) Restamp(ctx context.Context, path, stamp string) error {
	_, err := i.tx.ExecContext(ctx, "UPDATE documents SET stamp=? WHERE path=?", stamp, path)
	return err
}

func (i *Tx) Stamps(ctx context.Context) (map[string]string, error) {
	rows, err := i.tx.QueryContext(ctx, "SELECT path,stamp FROM documents")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	docs := map[string]string{}
	for rows.Next() {
		var name, stamp string
		if err := rows.Scan(&name, &stamp); err != nil {
			return nil, err
		}
		docs[name] = stamp
	}
	return docs, rows.Err()
}

func (i *Tx) Update(ctx context.Context, changed []Document, deleted []string) error {
	for _, path := range deleted {
		if _, err := i.tx.ExecContext(ctx, "DELETE FROM documents WHERE path=?", path); err != nil {
			return err
		}
	}
	for _, d := range changed {
		if _, err := i.tx.ExecContext(ctx, "INSERT OR REPLACE INTO documents(path,stamp,page) VALUES(?,?,?)", d.Path, d.Stamp, d.Page); err != nil {
			return err
		}
	}
	return nil
}

func (i *Tx) Pages(ctx context.Context, visit func([]byte) error) error {
	rows, err := i.tx.QueryContext(ctx, "SELECT page FROM documents ORDER BY path")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return err
		}
		if err := visit(data); err != nil {
			return err
		}
	}
	return rows.Err()
}
