// Package db owns the Hub and Manager SQLite stores.
package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

//go:embed migrations/hub/*.sql migrations/manager/*.sql
var migrations embed.FS

// Sets identifies the migration set a store owns.
type Sets uint8

const (
	HubSet Sets = 1 << iota
	ManagerSet
	AllSets = HubSet | ManagerSet
)

var setDirs = []struct {
	set  Sets
	part string
}{{HubSet, "hub"}, {ManagerSet, "manager"}}

const clockLayout = "2006-01-02T15:04:05.000000000Z"

func init() {
	sqlite.MustRegisterScalarFunction("persona_now", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		return time.Now().UTC().Format(clockLayout), nil
	})
}

type DB struct {
	pool      *pool
	sets      Sets
	path      string
	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

// Open creates the database file if necessary and applies its pending migrations.
func Open(ctx context.Context, path string, sets Sets) (*DB, error) {
	if sets == 0 || sets&^AllSets != 0 {
		return nil, fmt.Errorf("invalid SQLite migration sets: %d", sets)
	}
	if err := seedFromTemplate(path, sets); err != nil {
		return nil, err
	}
	d, err := openFile(ctx, path, sets, "rwc")
	if err != nil {
		return nil, err
	}
	if err := d.migrateFrom(ctx, migrations); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// Migrations returns the embedded SQLite migration files.
func Migrations() fs.FS { return migrations }

// OpenRaw opens a database file without running migrations (for migration tests).
func OpenRaw(ctx context.Context, path string, sets Sets) (*DB, error) {
	return openFile(ctx, path, sets, "rwc")
}

// MigrateFrom applies migrations from fsys for this database's sets.
func (d *DB) MigrateFrom(ctx context.Context, fsys fs.FS) error {
	return d.migrateFrom(ctx, fsys)
}

// OpenStandalone opens a database whose caller owns its schema.
func OpenStandalone(ctx context.Context, path string) (*DB, error) {
	return openFile(ctx, path, 0, "rwc")
}

// Attach opens an existing SQLite file without applying migrations.
func Attach(ctx context.Context, path string, sets Sets) (*DB, error) {
	return attachFile(ctx, path, sets, "rw")
}

// AttachReadOnly opens an existing SQLite file with an enforced read-only connection.
func AttachReadOnly(ctx context.Context, path string, sets Sets) (*DB, error) {
	return attachFile(ctx, path, sets, "ro")
}

func attachFile(ctx context.Context, path string, sets Sets, mode string) (*DB, error) {
	d, err := openFile(ctx, path, sets, mode)
	if err != nil {
		return nil, err
	}
	if err := d.checkOwner(ctx, d.pool); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) checkOwner(ctx context.Context, q queryRower) error {
	var other string
	switch d.sets {
	case HubSet:
		other = "manager"
	case ManagerSet:
		other = "hub"
	default:
		return nil
	}
	var found bool
	if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE part=$1)`, other).Scan(&found); err != nil {
		return err
	}
	if found {
		return fmt.Errorf("SQLite file belongs to %s", other)
	}
	return nil
}

// Check verifies an existing Hub database is readable without modifying it.
func Check(ctx context.Context, path string) error {
	d, err := AttachReadOnly(ctx, path, HubSet)
	if err != nil {
		return err
	}
	defer d.Close()
	var version int64
	return d.QueryRow(ctx, `SELECT version FROM schema_migrations WHERE part = 'hub' ORDER BY version DESC LIMIT 1`).Scan(&version)
}

func openFile(ctx context.Context, path string, sets Sets, mode string) (*DB, error) {
	if path == "" || strings.Contains(path, "://") || strings.HasPrefix(path, "file:") {
		return nil, errors.New("SQLite requires a database file path")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if mode == "rwc" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
		mode = "rw"
	}
	p := &pool{}
	if mode != "ro" {
		p.writer, err = newPool(ctx, path, mode, true, 1)
		if err != nil {
			return nil, err
		}
	}
	p.reader, err = newPool(ctx, path, "ro", false, 4)
	if err != nil {
		if p.writer != nil {
			_ = p.writer.Close()
		}
		return nil, err
	}
	return &DB{pool: p, sets: sets, path: path, closeDone: make(chan struct{})}, nil
}

func newPool(ctx context.Context, path, mode string, write bool, size int) (*sql.DB, error) {
	q := url.Values{
		"mode":          {mode},
		"_busy_timeout": {"10000"},
		"_foreign_keys": {"1"},
		"_synchronous":  {"NORMAL"},
		"_pragma":       {"temp_store(MEMORY)", "cache_size(-64000)", "wal_autocheckpoint(1000)"},
	}
	if write {
		q.Set("_journal_mode", "WAL")
		q.Set("_txlock", "immediate")
	}
	name := filepath.ToSlash(path)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	u := url.URL{Scheme: "file", Path: name, RawQuery: q.Encode()}
	pool, err := openCachedSQLite(u.String())
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(size)
	// Keep each reader's schema and prepared statements warm between bursts.
	pool.SetMaxIdleConns(size)
	if err := pool.PingContext(ctx); err != nil {
		_ = pool.Close()
		return nil, fmt.Errorf("open SQLite: %w", err)
	}
	var journal string
	if err := pool.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journal); err != nil {
		_ = pool.Close()
		return nil, err
	}
	if journal != "wal" {
		_ = pool.Close()
		return nil, fmt.Errorf("expected SQLite WAL mode, got %q", journal)
	}
	return pool, nil
}

// Path returns the SQLite database file path.
func (d *DB) Path() string { return d.path }

// Sets returns the migration sets this database was opened with.
func (d *DB) Sets() Sets { return d.sets }

// QueryRow runs a query against a read-only WAL snapshot.
func (d *DB) QueryRow(ctx context.Context, query string, args ...any) Row {
	return d.pool.QueryRow(ctx, query, args...)
}

// Query runs a query against a read-only WAL snapshot.
func (d *DB) Query(ctx context.Context, query string, args ...any) (Rows, error) {
	return d.pool.Query(ctx, query, args...)
}

// Exec executes a statement on the serialized writer.
func (d *DB) Exec(ctx context.Context, query string, args ...any) (Result, error) {
	return d.pool.Exec(ctx, query, args...)
}

// WriteRow executes a statement returning a single row on the serialized writer.
func (d *DB) WriteRow(ctx context.Context, query string, args ...any) Row {
	return d.pool.writeRow(ctx, query, args...)
}

// WriteRows executes a statement returning rows on the serialized writer.
func (d *DB) WriteRows(ctx context.Context, query string, args ...any) (Rows, error) {
	return d.pool.writeRows(ctx, query, args...)
}

// Begin starts an immediate write transaction on the serialized writer.
func (d *DB) Begin(ctx context.Context) (*Tx, error) {
	return d.pool.Begin(ctx)
}

// SetMaxOpenReadConns bounds the reader pool size (used in streaming tests).
func (d *DB) SetMaxOpenReadConns(n int) {
	d.pool.reader.SetMaxOpenConns(n)
}

// ReadPoolInUse returns the number of reader connections currently checked out.
func (d *DB) ReadPoolInUse() int {
	return d.pool.reader.Stats().InUse
}

// ReaderStats returns the reader pool statistics.
func (d *DB) ReaderStats() sql.DBStats { return d.pool.reader.Stats() }

// WriterWaitCount returns the number of waits for the serialized writer connection.
func (d *DB) WriterWaitCount() int64 { return d.pool.writer.Stats().WaitCount }

// Transaction starts an immediate transaction on the serialized writer.
func (d *DB) Transaction(ctx context.Context, fn func(*Tx) error) error {
	return transact(ctx, d.pool.writer, fn)
}

// ReadTransaction uses a WAL snapshot for several reads.
func (d *DB) ReadTransaction(ctx context.Context, fn func(*Tx) error) error {
	return transact(ctx, d.pool.reader, fn)
}

// VacuumInto writes a consistent snapshot to a new file using a reader.
func (d *DB) VacuumInto(ctx context.Context, path string) error {
	_, err := d.pool.reader.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
}

// Close is CloseContext with no bound of the caller's.
func (d *DB) Close() { _ = d.CloseContext(context.Background()) }

// CloseContext closes the store once the SQL in flight has ended: when it returns nil no statement runs any more and
// the files are nobody's here. ctx bounds the caller's wait, not the close.
func (d *DB) CloseContext(ctx context.Context) error {
	d.closeOnce.Do(func() {
		go func() {
			d.closeErr = closePool(d.pool.reader)
			if d.pool.writer != nil {
				d.closeErr = errors.Join(d.closeErr, closePool(d.pool.writer))
			}
			close(d.closeDone)
		}()
	})
	select {
	case <-d.closeDone:
		return d.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// closeWait bounds the wait for a statement whose rows nobody closes; past it the pool closes under it.
const closeWait = 30 * time.Second

// closePool closes pool with every one of its connections in hand. sql.DB.Close alone ends the idle ones and returns
// with the others still at work: they went on writing to a file its owner had already removed. The pool is held to
// what it has open first, so taking them all opens none.
func closePool(pool *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	open := max(1, pool.Stats().OpenConnections)
	pool.SetMaxOpenConns(open)
	held := make([]*sql.Conn, 0, open)
	for range open {
		conn, err := pool.Conn(ctx)
		if err != nil {
			break
		}
		held = append(held, conn)
	}
	err := pool.Close()
	for _, conn := range held {
		_ = conn.Close() // ends it: its pool is closed
	}
	return err
}

type migrationFile struct {
	part    string
	name    string
	version int64
}

func migrationPlan(files fs.FS, sets Sets) ([]migrationFile, error) {
	var plan []migrationFile
	for _, sd := range setDirs {
		if sets&sd.set == 0 {
			continue
		}
		entries, err := fs.ReadDir(files, "migrations/"+sd.part)
		if err != nil {
			return nil, err
		}
		seen := map[int64]string{}
		for _, entry := range entries {
			version, err := migrationVersion(entry.Name())
			if err != nil {
				return nil, err
			}
			if name := seen[version]; name != "" {
				return nil, fmt.Errorf("migration %s/%s duplicates version of %s", sd.part, entry.Name(), name)
			}
			seen[version] = entry.Name()
			plan = append(plan, migrationFile{sd.part, entry.Name(), version})
		}
	}
	return plan, nil
}

// MigrationNames returns the embedded migration ledger entries ("<version> <name>") for sets in version order.
func MigrationNames(sets Sets) ([]string, error) {
	plan, err := migrationPlan(migrations, sets)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(plan))
	for i, f := range plan {
		out[i] = fmt.Sprintf("%d %s", f.version, f.name)
	}
	return out, nil
}

type migrationKey struct {
	part    string
	version int64
}

func recordedMigrations(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (Rows, error)
}) (map[migrationKey]string, error) {
	rows, err := q.Query(ctx, `SELECT part, version, name FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	applied := make(map[migrationKey]string, 64)
	for rows.Next() {
		var part, name string
		var version int64
		if err := rows.Scan(&part, &version, &name); err != nil {
			return nil, err
		}
		applied[migrationKey{part, version}] = name
	}
	return applied, rows.Err()
}

func (d *DB) checkApplied(applied map[migrationKey]string, plan []migrationFile) (complete bool, err error) {
	var other string
	switch d.sets {
	case HubSet:
		other = "manager"
	case ManagerSet:
		other = "hub"
	}
	if other != "" {
		for k := range applied {
			if k.part == other {
				return false, fmt.Errorf("SQLite file belongs to %s", other)
			}
		}
	}
	complete = true
	for _, f := range plan {
		name, ok := applied[migrationKey{f.part, f.version}]
		if !ok {
			complete = false
			continue
		}
		if name != f.name {
			return false, fmt.Errorf("migration %s/%s recorded as %s", f.part, f.name, name)
		}
	}
	return complete, nil
}

func (d *DB) migrateFrom(ctx context.Context, files fs.FS) error {
	plan, err := migrationPlan(files, d.sets)
	if err != nil {
		return err
	}
	// Fast path on already-migrated databases: read the ledger once without acquiring the writer lock.
	if applied, err := recordedMigrations(ctx, d.pool); err == nil {
		complete, err := d.checkApplied(applied, plan)
		if err != nil {
			return err
		}
		if complete {
			return nil
		}
	}
	return d.Transaction(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			part TEXT NOT NULL, version INTEGER NOT NULL, name TEXT NOT NULL, applied_at TEXT NOT NULL,
			PRIMARY KEY (part, version))`); err != nil {
			return err
		}
		applied, err := recordedMigrations(ctx, tx)
		if err != nil {
			return err
		}
		complete, err := d.checkApplied(applied, plan)
		if err != nil || complete {
			return err
		}
		for _, f := range plan {
			if _, ok := applied[migrationKey{f.part, f.version}]; ok {
				continue
			}
			body, err := fs.ReadFile(files, "migrations/"+f.part+"/"+f.name)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(body)); err != nil {
				return fmt.Errorf("migration %s/%s: %w", f.part, f.name, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (part, version, name, applied_at) VALUES ($1,$2,$3,persona_now())`,
				f.part, f.version, f.name); err != nil {
				return err
			}
		}
		return nil
	})
}

// templateEnv, set to 1 by dbtest, makes Open start each new file of a test process as a byte copy of its
// migration set, migrated once per process, instead of running every migration for every test. Open still
// passes the copy through migrateFrom, which checks each recorded migration against the embedded set.
const templateEnv = "PERSONA_DBTEST_TEMPLATE"

var templates [AllSets + 1]struct {
	once sync.Once
	body []byte
	err  error
}

// seedMu makes the existence check and the copy one step for the Opens of a process, so a concurrent Open
// of the same path finds either no file or a complete copy.
var seedMu sync.Mutex

// seedFromTemplate writes the template of sets to a path that does not exist yet.
func seedFromTemplate(path string, sets Sets) error {
	if os.Getenv(templateEnv) != "1" || path == "" || strings.Contains(path, "://") || strings.HasPrefix(path, "file:") {
		return nil
	}
	seedMu.Lock()
	defer seedMu.Unlock()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	template := &templates[sets]
	template.once.Do(func() { template.body, template.err = buildTemplate(sets) })
	if template.err != nil {
		return fmt.Errorf("SQLite test template: %w", template.err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	} else if err != nil {
		return err
	}
	_, err = f.Write(template.body)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(path)
	}
	return err
}

// buildTemplate migrates a scratch file and returns its main file after a full WAL checkpoint.
func buildTemplate(sets Sets) ([]byte, error) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "persona-db-template-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "template.sqlite")
	d, err := openFile(ctx, path, sets, "rwc")
	if err != nil {
		return nil, err
	}
	err = d.migrateFrom(ctx, migrations)
	if err == nil {
		var busy, frames, copied int
		if err = d.pool.writeRow(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &copied); err == nil && busy != 0 {
			err = errors.New("WAL checkpoint was blocked")
		}
	}
	if err = errors.Join(err, d.CloseContext(ctx)); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func migrationVersion(name string) (int64, error) {
	if name == "0001_baseline.sql" {
		return 1, nil
	}
	const stampLayout = "20060102150405"
	prefix, suffix, _ := strings.Cut(name, "_")
	if _, err := time.Parse(stampLayout, prefix); err != nil || len(suffix) <= 4 || !strings.HasSuffix(suffix, ".sql") {
		return 0, fmt.Errorf("invalid migration %q: expected YYYYMMDDHHMMSS_name.sql", name)
	}
	return strconv.ParseInt(prefix, 10, 64)
}
