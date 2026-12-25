package legacyimport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type tablePlan struct {
	source   string
	target   string
	columns  []column
	archived bool
}

type column struct {
	name      string
	pgType    string
	generated bool
}

type postgresQueryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func postgresTables(ctx context.Context, src postgresQueryer) ([]string, error) {
	rows, err := src.Query(ctx, `
		SELECT n.nspname, c.relname
		FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname NOT IN ('information_schema', 'pg_catalog')
		  AND left(n.nspname,3)<>'pg_' AND c.relkind IN ('r','p')
		ORDER BY n.nspname, c.relname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var schema, table string
		if err := rows.Scan(&schema, &table); err != nil {
			return nil, err
		}
		if schema != "public" {
			return nil, fmt.Errorf("unexpected PostgreSQL schema %s", schema)
		}
		tables = append(tables, table)
	}
	return tables, rows.Err()
}

func tablePlans(ctx context.Context, src pgx.Tx, dst *sql.Tx, copyRows bool, archivable map[string]bool) ([]tablePlan, error) {
	tables, err := postgresTables(ctx, src)
	if err != nil {
		return nil, err
	}
	expected, err := sqliteTables(ctx, dst)
	if err != nil {
		return nil, err
	}
	inventory := make(map[string]bool, len(expected))
	for _, table := range expected {
		inventory[table] = true
	}
	var plans []tablePlan
	var extra []string
	for _, table := range tables {
		target := table
		if table == "schema_migrations" {
			target = "legacy_schema_migrations"
		}
		archive := !inventory[target] && archivable[table]
		if archive {
			target = "legacy_shared_" + table
		}
		if !inventory[target] && !(archive && copyRows) {
			extra = append(extra, table)
			continue
		}
		delete(inventory, target)
		plans = append(plans, tablePlan{source: table, target: target, archived: archive})
	}
	missing := keysOf(inventory)
	if len(missing) > 0 || len(extra) > 0 {
		return nil, fmt.Errorf("PostgreSQL table inventory differs: missing=%v unmapped=%v", missing, extra)
	}
	for i := range plans {
		p := &plans[i]
		if err := planColumns(ctx, src, dst, p, copyRows); err != nil {
			return nil, fmt.Errorf("table %s: %w", p.source, err)
		}
	}
	return plans, nil
}

func sqliteTables(ctx context.Context, dst *sql.Tx) ([]string, error) {
	rows, err := dst.QueryContext(ctx, `
		SELECT name FROM sqlite_schema
		WHERE type='table' AND name NOT GLOB 'sqlite_*'
		  AND name NOT IN ('schema_migrations', 'legacy_pg_sequences', 'resource_fence_tokens', 'resource_lease_sequence')
		ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func planColumns(ctx context.Context, src pgx.Tx, dst *sql.Tx, plan *tablePlan, copyRows bool) error {
	columns, err := postgresColumns(ctx, src, plan.source)
	if err != nil {
		return err
	}
	plan.columns = columns
	if plan.archived {
		for i := range plan.columns {
			plan.columns[i].generated = false
		}
		if copyRows {
			if err := createArchiveTable(ctx, dst, *plan); err != nil {
				return err
			}
		}
	}
	return checkColumns(ctx, dst, *plan)
}

func postgresColumns(ctx context.Context, src pgx.Tx, table string) ([]column, error) {
	rows, err := src.Query(ctx, `
		SELECT a.attname, t.typname, a.attgenerated <> ''
		  FROM pg_attribute a JOIN pg_type t ON t.oid=a.atttypid
		  JOIN pg_class c ON c.oid=a.attrelid JOIN pg_namespace n ON n.oid=c.relnamespace
		 WHERE n.nspname='public' AND c.relname=$1 AND a.attnum>0 AND NOT a.attisdropped
		 ORDER BY a.attnum`, table)
	if err != nil {
		return nil, err
	}
	var columns []column
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.name, &c.pgType, &c.generated); err != nil {
			rows.Close()
			return nil, err
		}
		columns = append(columns, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range columns {
		if c.pgType == "_text" {
			var unsupported bool
			name := quote(c.name)
			q := `SELECT EXISTS (SELECT 1 FROM public.` + quote(table) +
				` WHERE array_ndims(` + name + `) > 1 OR array_lower(` + name + `,1) <> 1)`
			if err := src.QueryRow(ctx, q).Scan(&unsupported); err != nil {
				return nil, err
			}
			if unsupported {
				return nil, fmt.Errorf("column %s contains an array with unsupported dimensions or lower bound", c.name)
			}
		}
	}
	return columns, nil
}

func checkColumns(ctx context.Context, dst *sql.Tx, plan tablePlan) error {
	drows, err := dst.QueryContext(ctx, `SELECT name, type, hidden FROM pragma_table_xinfo(?)`, plan.target)
	if err != nil {
		return err
	}
	defer drows.Close()
	type dstColumn struct {
		kind      string
		generated bool
	}
	expected := map[string]dstColumn{}
	for drows.Next() {
		var name, kind string
		var hidden int
		if err := drows.Scan(&name, &kind, &hidden); err != nil {
			return err
		}
		expected[name] = dstColumn{kind, hidden == 2 || hidden == 3}
	}
	if err := drows.Err(); err != nil {
		return err
	}
	if plan.target == "assistant_views" {
		// PostgreSQL supplied xmin automatically. SQLite maintains its own cache revision.
		if expected["row_revision"] != (dstColumn{kind: "INTEGER"}) {
			return errors.New("assistant view cache revision column is missing")
		}
		delete(expected, "row_revision")
	}
	for _, c := range plan.columns {
		want := dstColumn{sqliteType(c.pgType), c.generated}
		found, ok := expected[c.name]
		if want.kind == "" || !ok || found != want {
			return fmt.Errorf("column %s has no matching SQLite storage for PostgreSQL type %s", c.name, c.pgType)
		}
		delete(expected, c.name)
	}
	if len(expected) > 0 {
		return fmt.Errorf("columns missing from PostgreSQL: %v", keysOf(expected))
	}
	return nil
}

func sqliteType(pgType string) string {
	switch pgType {
	case "int2", "int4", "int8", "bool":
		return "INTEGER"
	case "float4", "float8":
		return "REAL"
	case "bytea":
		return "BLOB"
	case "text", "uuid", "json", "jsonb", "date", "timestamptz", "_text":
		return "TEXT"
	}
	return ""
}

func sourceExpression(c column) string {
	name := quote(c.name)
	switch c.pgType {
	case "_text":
		return "array_to_json(" + name + ")::text"
	case "uuid", "json", "jsonb", "date":
		return name + "::text"
	}
	return name
}

func compareTable(ctx context.Context, src pgx.Tx, dst *sql.Tx, plan tablePlan, copyRows bool) (TableReport, error) {
	expressions := make([]string, 0, len(plan.columns))
	targetCols := make([]string, 0, len(plan.columns))
	writableCols := make([]string, 0, len(plan.columns))
	var indexes []int
	for i, c := range plan.columns {
		expressions = append(expressions, sourceExpression(c))
		q := quote(c.name)
		targetCols = append(targetCols, q)
		if !c.generated {
			writableCols = append(writableCols, q)
			indexes = append(indexes, i)
		}
	}
	target := quote(plan.target)
	var insert *sql.Stmt
	if copyRows {
		placeholders := strings.Repeat("?,", len(writableCols)-1) + "?"
		var err error
		insert, err = dst.PrepareContext(ctx, "INSERT INTO "+target+" ("+strings.Join(writableCols, ",")+") VALUES ("+placeholders+")")
		if err != nil {
			return TableReport{}, err
		}
		defer insert.Close()
	}
	sourceQuery := "SELECT " + strings.Join(expressions, ",") + " FROM public." + quote(plan.source)
	srcHashes, err := sourceHashes(ctx, src, sourceQuery, insert, indexes)
	if err != nil {
		return TableReport{}, err
	}
	destQuery := "SELECT " + strings.Join(targetCols, ",") + " FROM " + target
	dstHashes, err := targetHashes(ctx, dst, destQuery, len(plan.columns))
	if err != nil {
		return TableReport{}, err
	}
	if len(srcHashes) != len(dstHashes) {
		return TableReport{}, fmt.Errorf("row count differs (PostgreSQL %d, SQLite %d)", len(srcHashes), len(dstHashes))
	}
	srcDigest, dstDigest := tableDigest(srcHashes), tableDigest(dstHashes)
	if srcDigest != dstDigest {
		return TableReport{}, errors.New("stored row content differs")
	}
	return TableReport{Name: plan.source, Rows: len(srcHashes), SHA256: srcDigest, Archived: plan.archived}, nil
}

func sourceHashes(ctx context.Context, src pgx.Tx, query string, insert *sql.Stmt, writable []int) ([][sha256.Size]byte, error) {
	rows, err := src.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hashes [][sha256.Size]byte
	args := make([]any, len(writable))
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, err
		}
		for i, v := range values {
			values[i], err = normalize(v)
			if err != nil {
				return nil, fmt.Errorf("row %d column %d: %w", len(hashes)+1, i+1, err)
			}
		}
		if insert != nil {
			for i, index := range writable {
				args[i] = values[index]
			}
			if _, err := insert.ExecContext(ctx, args...); err != nil {
				return nil, fmt.Errorf("store row %d: %w", len(hashes)+1, err)
			}
		}
		hashes = append(hashes, rowDigest(values))
	}
	return hashes, rows.Err()
}

func targetHashes(ctx context.Context, dst *sql.Tx, query string, width int) ([][sha256.Size]byte, error) {
	rows, err := dst.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values, pointers := make([]any, width), make([]any, width)
	for i := range values {
		pointers[i] = &values[i]
	}
	var hashes [][sha256.Size]byte
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		for i, v := range values {
			values[i], err = normalize(v)
			if err != nil {
				return nil, fmt.Errorf("verify row %d column %d: %w", len(hashes)+1, i+1, err)
			}
		}
		hashes = append(hashes, rowDigest(values))
	}
	return hashes, rows.Err()
}

func normalize(v any) (any, error) {
	switch v := v.(type) {
	case nil, int64, string, []byte:
		return v, nil
	case bool:
		if v {
			return int64(1), nil
		}
		return int64(0), nil
	case int16:
		return int64(v), nil
	case int32:
		return int64(v), nil
	case float32:
		return normalize(float64(v))
	case float64:
		if math.IsNaN(v) {
			return nil, errors.New("NaN has no SQLite REAL representation")
		}
		if v == 0 {
			return float64(0), nil
		}
		return v, nil
	case time.Time:
		if v.Year() < 1 || v.Year() > 9999 {
			return nil, errors.New("timestamp outside the fixed UTC storage range")
		}
		return v.UTC().Format(timestampLayout), nil
	default:
		return nil, fmt.Errorf("unsupported database value type %T", v)
	}
}

func rowDigest(row []any) [sha256.Size]byte {
	h := sha256.New()
	for _, v := range row {
		switch v := v.(type) {
		case nil:
			h.Write([]byte{'N'})
		case int64:
			h.Write([]byte{'I'})
			hashUint64(h, uint64(v))
		case float64:
			h.Write([]byte{'F'})
			hashUint64(h, math.Float64bits(v))
		case string:
			h.Write([]byte{'T'})
			hashUint64(h, uint64(len(v)))
			h.Write([]byte(v))
		case []byte:
			h.Write([]byte{'B'})
			hashUint64(h, uint64(len(v)))
			h.Write(v)
		}
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}

func hashUint64(h hash.Hash, v uint64) {
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], v)
	h.Write(raw[:])
}

func tableDigest(hashes [][sha256.Size]byte) string {
	slices.SortFunc(hashes, func(a, b [sha256.Size]byte) int { return bytes.Compare(a[:], b[:]) })
	h := sha256.New()
	for _, row := range hashes {
		h.Write(row[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}
