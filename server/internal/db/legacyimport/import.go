// Package legacyimport copies a PostgreSQL snapshot into the embedded storage format.
package legacyimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/shannon0321/jarvis/server/internal/db"
)

const timestampLayout = "2006-01-02T15:04:05.000000000Z"

// Sources contains the DSNs for the two existing PostgreSQL stores.
type Sources struct {
	Hub     string
	Manager string
}

// Options selects where the verified pair is written and which checks the run enforces.
type Options struct {
	OutputDir        string
	VerifyOnly       bool
	RequireQuiescent bool
}

// Report contains table and sequence evidence for both databases.
type Report struct {
	Hub     DatabaseReport `json:"hub"`
	Manager DatabaseReport `json:"manager"`
}

// DatabaseReport records a digest of every source value read back from SQLite.
type DatabaseReport struct {
	Tables    []TableReport    `json:"tables"`
	Sequences []SequenceReport `json:"sequences"`
}

// TableReport is the row count and SHA-256 over the sorted canonical row hashes.
type TableReport struct {
	Name     string `json:"name"`
	Rows     int    `json:"rows"`
	SHA256   string `json:"sha256"`
	Archived bool   `json:"archived,omitempty"`
}

// Run verifies a PostgreSQL snapshot against the corresponding SQLite files. In
// copy mode it publishes the two verified files together into a new directory.
func Run(ctx context.Context, sources Sources, opts Options) (_ Report, err error) {
	defer func() { err = redactPostgresError(err) }()
	output, err := filepath.Abs(opts.OutputDir)
	if err != nil {
		return Report{}, err
	}
	target := output
	if !opts.VerifyOnly {
		if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return Report{}, err
			}
			return Report{}, errors.New("output directory already exists")
		}
		target, err = os.MkdirTemp(filepath.Dir(output), ".persona-sqlite-import-")
		if err != nil {
			return Report{}, err
		}
		defer os.RemoveAll(target)
	}

	hub, err := snapshot(ctx, sources.Hub, "persona", opts.RequireQuiescent)
	if err != nil {
		return Report{}, fmt.Errorf("hub PostgreSQL: %w", err)
	}
	defer hub.close()
	manager, err := snapshot(ctx, sources.Manager, "persona_manager", opts.RequireQuiescent)
	if err != nil {
		return Report{}, fmt.Errorf("manager PostgreSQL: %w", err)
	}
	defer manager.close()

	archive, err := findArchive(ctx, hub.tx, manager.tx)
	if err != nil {
		return Report{}, fmt.Errorf("legacy shared database: %w", err)
	}
	var out Report
	for _, part := range []struct {
		name string
		set  db.Sets
		src  *postgresSnapshot
		old  archiveInventory
		out  *DatabaseReport
	}{
		{"hub", db.HubSet, hub, archive, &out.Hub},
		{"manager", db.ManagerSet, manager, archiveInventory{}, &out.Manager},
	} {
		path := filepath.Join(target, part.name+".sqlite")
		*part.out, err = compare(ctx, part.src.tx, path, part.set, opts.VerifyOnly, part.old)
		if err != nil {
			return Report{}, fmt.Errorf("%s: %w", part.name, err)
		}
	}
	if opts.RequireQuiescent {
		if err := unchangedSequences(ctx, hub); err != nil {
			return Report{}, fmt.Errorf("hub PostgreSQL final sequence check: %w", err)
		}
		if err := unchangedSequences(ctx, manager); err != nil {
			return Report{}, fmt.Errorf("manager PostgreSQL final sequence check: %w", err)
		}
		if err := requireQuiescent(ctx, hub.tx); err != nil {
			return Report{}, fmt.Errorf("hub PostgreSQL final quiescence: %w", err)
		}
		if err := requireQuiescent(ctx, manager.tx); err != nil {
			return Report{}, fmt.Errorf("manager PostgreSQL final quiescence: %w", err)
		}
	}
	if !opts.VerifyOnly {
		if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return Report{}, err
			}
			return Report{}, errors.New("output directory already exists")
		}
		if err := os.Rename(target, output); err != nil {
			return Report{}, fmt.Errorf("publish verified SQLite pair: %w", err)
		}
	}
	return out, nil
}

type postgresSnapshot struct {
	conn      *pgx.Conn
	tx        pgx.Tx
	sequences map[string]sequenceState
}

func snapshot(ctx context.Context, dsn, name string, quiescent bool) (*postgresSnapshot, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid connection settings")
	}
	if dsn == "" {
		cfg.Database = name
	}
	cfg.RuntimeParams["application_name"] = "persona-migrate-sqlite"
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, connectionError(cfg, err)
	}
	var tables []string
	if quiescent {
		if err := requireQuiescent(ctx, conn); err != nil {
			_ = conn.Close(context.Background())
			return nil, err
		}
		tables, err = postgresTables(ctx, conn)
		if err != nil {
			_ = conn.Close(context.Background())
			return nil, err
		}
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		_ = conn.Close(context.Background())
		return nil, err
	}
	s := &postgresSnapshot{conn: conn, tx: tx}
	if _, err := tx.Exec(ctx, `SET LOCAL search_path TO pg_catalog; SET LOCAL DateStyle TO 'ISO, YMD'; SET LOCAL row_security TO off`); err != nil {
		s.close()
		return nil, err
	}
	if quiescent {
		if err := s.lockTables(ctx, tables); err != nil {
			s.close()
			return nil, err
		}
		return s, nil
	}
	var snapshot string
	if err := tx.QueryRow(ctx, `SELECT pg_current_snapshot()::text`).Scan(&snapshot); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *postgresSnapshot) lockTables(ctx context.Context, tables []string) error {
	if len(tables) == 0 {
		return errors.New("source has no tables to lock")
	}
	qualified := make([]string, len(tables))
	for i, table := range tables {
		qualified[i] = "public." + quote(table)
	}
	if _, err := s.tx.Exec(ctx, "LOCK TABLE "+strings.Join(qualified, ",")+" IN SHARE MODE NOWAIT"); err != nil {
		return fmt.Errorf("lock source tables for the final copy: %w", err)
	}
	// Read the inventory after acquiring the locks, which fixes the repeatable-read snapshot.
	current, err := postgresTables(ctx, s.tx)
	if err != nil {
		return err
	}
	if !slices.Equal(current, tables) {
		return errors.New("source table inventory changed while taking the locks")
	}
	s.sequences, err = postgresSequenceStates(ctx, s.tx)
	return err
}

type postgresReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func requireQuiescent(ctx context.Context, reader postgresReader) error {
	var clients, prepared int
	if err := reader.QueryRow(ctx, `SELECT pg_stat_clear_snapshot()`).Scan(nil); err != nil {
		return fmt.Errorf("refresh PostgreSQL connection statistics: %w", err)
	}
	if err := reader.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
		 AND pid<>pg_backend_pid() AND backend_type='client backend'),
		(SELECT count(*) FROM pg_prepared_xacts WHERE database=current_database())`).Scan(&clients, &prepared); err != nil {
		return fmt.Errorf("read PostgreSQL connection statistics: %w", err)
	}
	if clients != 0 || prepared != 0 {
		return fmt.Errorf("source has %d other client connections and %d prepared transactions", clients, prepared)
	}
	return nil
}

func (s *postgresSnapshot) close() {
	_ = s.tx.Rollback(context.Background())
	_ = s.conn.Close(context.Background())
}

func compare(ctx context.Context, src pgx.Tx, path string, sets db.Sets, verifyOnly bool, archive archiveInventory) (DatabaseReport, error) {
	if !verifyOnly {
		store, err := db.Open(ctx, path, sets)
		if err != nil {
			return DatabaseReport{}, err
		}
		if err := store.CloseContext(ctx); err != nil {
			return DatabaseReport{}, err
		}
		if err := os.Chmod(path, 0600); err != nil {
			return DatabaseReport{}, err
		}
	}
	mode := "rw"
	if verifyOnly {
		mode = "ro"
	}
	filename := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" {
		filename = "/" + filename
	}
	dsn := (&url.URL{Scheme: "file", Path: filename}).String() +
		"?mode=" + mode + "&_pragma=foreign_keys(ON)&_pragma=synchronous(FULL)"
	dst, err := sql.Open("sqlite", dsn)
	if err != nil {
		return DatabaseReport{}, err
	}
	defer dst.Close()
	tx, err := dst.BeginTx(ctx, &sql.TxOptions{ReadOnly: verifyOnly})
	if err != nil {
		return DatabaseReport{}, err
	}
	defer tx.Rollback()
	if !verifyOnly {
		restore, err := pauseTriggers(ctx, tx)
		if err != nil {
			return DatabaseReport{}, err
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys=ON`); err != nil {
			return DatabaseReport{}, err
		}
		report, err := compareTablesAndSequences(ctx, src, tx, true, archive)
		if err != nil {
			return report, err
		}
		if err := restore(); err != nil {
			return report, err
		}
		if err := checkIntegrity(ctx, tx); err != nil {
			return report, err
		}
		if err := tx.Commit(); err != nil {
			return report, err
		}
		var busy, frames, checkpointed int
		err = dst.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed)
		if err != nil {
			return report, fmt.Errorf("checkpoint imported SQLite: %w", err)
		}
		if busy != 0 || frames != checkpointed {
			return report, fmt.Errorf("incomplete SQLite checkpoint: busy=%d frames=%d checkpointed=%d", busy, frames, checkpointed)
		}
		return report, dst.Close()
	}
	report, err := compareTablesAndSequences(ctx, src, tx, false, archive)
	if err != nil {
		return report, err
	}
	return report, checkIntegrity(ctx, tx)
}

func compareTablesAndSequences(ctx context.Context, src pgx.Tx, dst *sql.Tx, copyRows bool, archive archiveInventory) (DatabaseReport, error) {
	tables, err := tablePlans(ctx, src, dst, copyRows, archive.tables)
	if err != nil {
		return DatabaseReport{}, err
	}
	var report DatabaseReport
	for _, table := range tables {
		t, err := compareTable(ctx, src, dst, table, copyRows)
		if err != nil {
			return report, fmt.Errorf("table %s: %w", table.source, err)
		}
		report.Tables = append(report.Tables, t)
	}
	report.Sequences, err = compareSequences(ctx, src, dst, copyRows, archive.sequences)
	return report, err
}

func pauseTriggers(ctx context.Context, tx *sql.Tx) (func() error, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, sql FROM sqlite_schema WHERE type='trigger' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	triggers := map[string]string{}
	var names []string
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			_ = rows.Close()
			return nil, err
		}
		names = append(names, name)
		triggers[name] = ddl
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, name := range names {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER `+quote(name)); err != nil {
			return nil, err
		}
	}
	return func() error {
		for _, name := range names {
			if _, err := tx.ExecContext(ctx, triggers[name]); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

func checkIntegrity(ctx context.Context, tx *sql.Tx) error {
	var integrity string
	if err := tx.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("SQLite integrity check failed")
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var index int
		if err := rows.Scan(&table, &rowid, &parent, &index); err != nil {
			return err
		}
		return fmt.Errorf("foreign key check failed: %s references %s (constraint %d)", table, parent, index)
	}
	return rows.Err()
}

func quote(id string) string { return pgx.Identifier{id}.Sanitize() }

func keysOf[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
