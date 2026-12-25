package db

import (
	"context"
	"fmt"
)

// Migration describes an applied schema migration in a snapshot.
type Migration struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Part    string `json:"part"`
}

func (d *DB) SnapshotSchema(ctx context.Context) (string, []Migration, error) {
	var version string
	if err := d.QueryRow(ctx, `SELECT sqlite_version()`).Scan(&version); err != nil {
		return "", nil, err
	}
	rows, err := d.Query(ctx, `SELECT version, name, part FROM schema_migrations ORDER BY part, version`)
	if err != nil {
		return "", nil, err
	}
	schema, err := CollectRows(rows, func(row CollectableRow) (Migration, error) {
		var m Migration
		err := row.Scan(&m.Version, &m.Name, &m.Part)
		return m, err
	})
	return version, schema, err
}

func (d *DB) CheckIntegrity(ctx context.Context) error {
	var result string
	if err := d.QueryRow(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("SQLite integrity check: %s", result)
	}
	var violations int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return fmt.Errorf("SQLite foreign-key check found %d violations", violations)
	}
	return nil
}
