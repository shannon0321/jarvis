package legacyimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"

	"github.com/jackc/pgx/v5"
)

// SequenceReport records a PostgreSQL sequence's saved state and the SQLite value it established.
type SequenceReport struct {
	Name         string `json:"name"`
	LastValue    int64  `json:"last_value"`
	Called       bool   `json:"is_called"`
	SQLiteCursor int64  `json:"sqlite_cursor"`
	Archived     bool   `json:"archived,omitempty"`
}

type sequencePlan struct {
	table     string
	column    string
	singleton bool
}

type sequenceState struct {
	lastValue int64
	called    bool
}

func postgresSequenceNames(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname='public' AND c.relkind='S' ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func postgresSequenceStates(ctx context.Context, tx pgx.Tx) (map[string]sequenceState, error) {
	names, err := postgresSequenceNames(ctx, tx)
	if err != nil {
		return nil, err
	}
	states := make(map[string]sequenceState, len(names))
	for _, name := range names {
		state, err := readSequenceState(ctx, tx, name)
		if err != nil {
			return nil, err
		}
		states[name] = state
	}
	return states, nil
}

func readSequenceState(ctx context.Context, tx pgx.Tx, name string) (sequenceState, error) {
	var state sequenceState
	err := tx.QueryRow(ctx, "SELECT last_value,is_called FROM public."+quote(name)).Scan(&state.lastValue, &state.called)
	if err != nil {
		return state, fmt.Errorf("read %s: %w", name, err)
	}
	return state, nil
}

func unchangedSequences(ctx context.Context, source *postgresSnapshot) error {
	current, err := postgresSequenceStates(ctx, source.tx)
	if err != nil {
		return err
	}
	if !maps.Equal(current, source.sequences) {
		return errors.New("source sequence state changed during the final copy")
	}
	return nil
}

func sequenceTarget(name string) (sequencePlan, bool) {
	switch name {
	case "agent_lifecycle_revision":
		return sequencePlan{"agent_lifecycle_events", "revision", false}, true
	case "resource_fence_tokens":
		return sequencePlan{"resource_fence_tokens", "", true}, true
	case "resource_leases_seq_seq":
		return sequencePlan{"resource_lease_sequence", "seq", true}, true
	}
	return sequencePlan{}, false
}

func compareSequences(ctx context.Context, src pgx.Tx, dst *sql.Tx, copyRows bool, archivable map[string]bool) ([]SequenceReport, error) {
	type sourceSequence struct {
		name   string
		target sequencePlan
	}
	rows, err := src.Query(ctx, `
		SELECT n.nspname, s.relname, coalesce(t.relname, ''), coalesce(a.attname, ''),
		       q.seqincrement, q.seqmin, q.seqcycle
		  FROM pg_sequence q JOIN pg_class s ON s.oid=q.seqrelid
		  JOIN pg_namespace n ON n.oid=s.relnamespace
		  LEFT JOIN pg_depend d ON d.classid='pg_class'::regclass AND d.objid=s.oid
		    AND d.refclassid='pg_class'::regclass AND d.deptype IN ('a','i') AND d.refobjsubid>0
		  LEFT JOIN pg_class t ON t.oid=d.refobjid
		  LEFT JOIN pg_attribute a ON a.attrelid=d.refobjid AND a.attnum=d.refobjsubid
		 WHERE n.nspname NOT IN ('information_schema','pg_catalog') AND left(n.nspname,3)<>'pg_'
		 ORDER BY n.nspname, s.relname`)
	if err != nil {
		return nil, err
	}
	var sources []sourceSequence
	for rows.Next() {
		var namespace, name, table, column string
		var increment, minimum int64
		var cycle bool
		if err := rows.Scan(&namespace, &name, &table, &column, &increment, &minimum, &cycle); err != nil {
			rows.Close()
			return nil, err
		}
		if namespace != "public" || increment != 1 || minimum != 1 || cycle {
			rows.Close()
			return nil, fmt.Errorf("unsupported PostgreSQL sequence %s.%s", namespace, name)
		}
		plan, special := sequenceTarget(name)
		if !special {
			plan = sequencePlan{table: table, column: column}
		}
		sources = append(sources, sourceSequence{name, plan})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	expected, err := sequenceTables(ctx, dst)
	if err != nil {
		return nil, err
	}
	var result []SequenceReport
	for _, seq := range sources {
		archived := !expected[seq.target.table]
		if archived && !archivable[seq.name] {
			return nil, fmt.Errorf("sequence %s does not map to an SQLite counter", seq.name)
		}
		delete(expected, seq.target.table)
		report, err := verifySequence(ctx, src, dst, seq.name, seq.target, copyRows, archived)
		if err != nil {
			return nil, fmt.Errorf("sequence %s: %w", seq.name, err)
		}
		result = append(result, report)
	}
	if len(expected) > 0 {
		return nil, fmt.Errorf("SQLite counters without PostgreSQL sequences: %v", keysOf(expected))
	}
	var archived int
	if err := dst.QueryRowContext(ctx, `SELECT count(*) FROM legacy_pg_sequences`).Scan(&archived); err != nil {
		return nil, err
	}
	if archived != len(result) {
		return nil, fmt.Errorf("sequence archive count differs (PostgreSQL %d, SQLite %d)", len(result), archived)
	}
	return result, nil
}

func sequenceTables(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table'
		AND (instr(sql,'AUTOINCREMENT')>0 OR name IN ('resource_fence_tokens','resource_lease_sequence'))`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[name] = true
	}
	return names, rows.Err()
}

func verifySequence(ctx context.Context, src pgx.Tx, dst *sql.Tx, name string, plan sequencePlan, copyRows, archived bool) (SequenceReport, error) {
	state, err := readSequenceState(ctx, src, name)
	if err != nil {
		return SequenceReport{}, err
	}
	r := SequenceReport{Name: name, LastValue: state.lastValue, Called: state.called, Archived: archived}
	if err := verifySequenceArchive(ctx, dst, r, copyRows); archived || err != nil {
		return r, err
	}
	r.SQLiteCursor = r.LastValue
	if !r.Called {
		r.SQLiteCursor--
	}
	if plan.column != "" {
		table, column := plan.table, plan.column
		if plan.singleton {
			table, column = "resource_leases", "seq"
		}
		var maxValue int64
		if err := dst.QueryRowContext(ctx, "SELECT coalesce(max("+quote(column)+"),0) FROM "+quote(table)).Scan(&maxValue); err != nil {
			return r, err
		}
		r.SQLiteCursor = max(r.SQLiteCursor, maxValue)
	}
	if copyRows {
		if plan.singleton {
			if _, err := dst.ExecContext(ctx, "UPDATE "+quote(plan.table)+" SET value=? WHERE id=1", r.SQLiteCursor); err != nil {
				return r, err
			}
		} else {
			if _, err := dst.ExecContext(ctx, `DELETE FROM sqlite_sequence WHERE name=?`, plan.table); err != nil {
				return r, err
			}
			if _, err := dst.ExecContext(ctx, `INSERT INTO sqlite_sequence(name,seq) VALUES (?,?)`, plan.table, r.SQLiteCursor); err != nil {
				return r, err
			}
		}
	}
	var cursor int64
	if plan.singleton {
		if err := dst.QueryRowContext(ctx, "SELECT value FROM "+quote(plan.table)+" WHERE id=1").Scan(&cursor); err != nil {
			return r, err
		}
	} else if err := dst.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name=?`, plan.table).Scan(&cursor); err != nil {
		return r, err
	}
	if cursor != r.SQLiteCursor {
		return r, errors.New("stored SQLite sequence cursor differs")
	}
	return r, nil
}

func verifySequenceArchive(ctx context.Context, dst *sql.Tx, r SequenceReport, copyRows bool) error {
	if copyRows {
		if _, err := dst.ExecContext(ctx, `INSERT INTO legacy_pg_sequences(name,last_value,is_called) VALUES (?,?,?)`, r.Name, r.LastValue, r.Called); err != nil {
			return err
		}
	}
	var lastValue int64
	var called bool
	if err := dst.QueryRowContext(ctx, `SELECT last_value,is_called FROM legacy_pg_sequences WHERE name=?`, r.Name).Scan(&lastValue, &called); err != nil {
		return err
	}
	if lastValue != r.LastValue || called != r.Called {
		return errors.New("stored PostgreSQL sequence state differs")
	}
	return nil
}
