package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var ErrNoRows = sql.ErrNoRows

// Row is the scan interface shared by single-row and streaming queries.
type Row interface {
	Scan(...any) error
}

type queryRower interface {
	QueryRow(ctx context.Context, query string, args ...any) Row
}

type CollectableRow = Row

// Rows is a SQLite result stream.
type Rows interface {
	Row
	Next() bool
	Close() error
	Err() error
}

type Result int64

func (r Result) RowsAffected() int64 { return int64(r) }

type pool struct{ reader, writer *sql.DB }

func (p *pool) Exec(ctx context.Context, query string, args ...any) (Result, error) {
	if p.writer == nil {
		return 0, errReadOnly
	}
	return execute(ctx, p.writer, query, args)
}

func (p *pool) Query(ctx context.Context, query string, args ...any) (Rows, error) {
	return queryRows(ctx, p.reader, query, args)
}

func (p *pool) QueryRow(ctx context.Context, query string, args ...any) Row {
	return queryRow(ctx, p.reader, query, args)
}

func (p *pool) writeRow(ctx context.Context, query string, args ...any) Row {
	if p.writer == nil {
		return errorRow{errReadOnly}
	}
	return queryRow(ctx, p.writer, query, args)
}

func (p *pool) Begin(ctx context.Context) (*Tx, error) {
	return begin(ctx, p.writer)
}

type Tx struct{ tx *sql.Tx }

var errReadOnly = errors.New("SQLite store is read-only")

func begin(ctx context.Context, pool *sql.DB) (*Tx, error) {
	if pool == nil {
		return nil, errReadOnly
	}
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &Tx{tx}, nil
}

func transact(ctx context.Context, pool *sql.DB, fn func(*Tx) error) error {
	tx, err := begin(ctx, pool)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (t *Tx) Exec(ctx context.Context, query string, args ...any) (Result, error) {
	return execute(ctx, t.tx, query, args)
}

func (t *Tx) Query(ctx context.Context, query string, args ...any) (Rows, error) {
	return queryRows(ctx, t.tx, query, args)
}

func (t *Tx) QueryRow(ctx context.Context, query string, args ...any) Row {
	return queryRow(ctx, t.tx, query, args)
}

func (t *Tx) Commit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return t.tx.Commit()
}

func (t *Tx) Rollback(context.Context) error { return t.tx.Rollback() }

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func execute(ctx context.Context, ex executor, q string, args []any) (Result, error) {
	bound, err := bindArgs(args)
	if err != nil {
		return 0, err
	}
	r, err := ex.ExecContext(ctx, q, bound...)
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	return Result(n), err
}

func queryRows(ctx context.Context, ex querier, q string, args []any) (Rows, error) {
	bound, err := bindArgs(args)
	if err != nil {
		return nil, err
	}
	r, err := ex.QueryContext(ctx, q, bound...)
	if err != nil {
		return nil, err
	}
	return &rows{r}, nil
}

func bindArgs(args []any) ([]any, error) {
	var out []any
	for i, arg := range args {
		var value any
		switch a := arg.(type) {
		case time.Time:
			value = a.UTC().Format(clockLayout)
		case *time.Time:
			if a != nil {
				value = a.UTC().Format(clockLayout)
			}
		case json.RawMessage:
			if a != nil {
				value = string(a)
			}
		case []time.Time:
			values := make([]string, len(a))
			for j, moment := range a {
				values[j] = moment.UTC().Format(clockLayout)
			}
			raw, _ := json.Marshal(values)
			value = string(raw)
		case []string:
			if a != nil {
				raw, _ := json.Marshal(a)
				value = string(raw)
			}
		case string:
			if strings.ContainsRune(a, 0) {
				return nil, fmt.Errorf("database parameter %d contains NUL", i+1)
			}
			continue
		case *string:
			if a != nil && strings.ContainsRune(*a, 0) {
				return nil, fmt.Errorf("database parameter %d contains NUL", i+1)
			}
			continue
		default:
			continue
		}
		if out == nil {
			out = slices.Clone(args)
		}
		out[i] = value
	}
	if out == nil {
		return args, nil
	}
	return out, nil
}

type singleRowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func queryRow(ctx context.Context, ex singleRowQuerier, q string, args []any) Row {
	bound, err := bindArgs(args)
	if err != nil {
		return errorRow{err}
	}
	return row{ex.QueryRowContext(ctx, q, bound...)}
}

type row struct{ *sql.Row }

func (r row) Scan(dest ...any) error { return r.Row.Scan(scanTargets(dest)...) }

type errorRow struct{ err error }

func (r errorRow) Scan(...any) error { return r.err }

type rows struct{ *sql.Rows }

func (r *rows) Scan(dest ...any) error { return r.Rows.Scan(scanTargets(dest)...) }

func scanTargets(dest []any) []any {
	var out []any
	for i, p := range dest {
		var target any
		switch p := p.(type) {
		case *time.Time:
			target = scanFunc(func(v any) error { return scanTime(p, v) })
		case **time.Time:
			target = scanFunc(func(v any) error {
				if v == nil {
					*p = nil
					return nil
				}
				var t time.Time
				if err := scanTime(&t, v); err != nil {
					return err
				}
				*p = &t
				return nil
			})
		case *json.RawMessage:
			target = scanFunc(func(v any) error {
				switch v := v.(type) {
				case string:
					*p = json.RawMessage(v)
				case []byte:
					*p = append((*p)[:0], v...)
				case nil:
					*p = nil
				default:
					return fmt.Errorf("scan JSON from %T", v)
				}
				return nil
			})
		case *[]string:
			target = scanFunc(func(v any) error {
				switch v := v.(type) {
				case string:
					return json.Unmarshal([]byte(v), p)
				case []byte:
					return json.Unmarshal(v, p)
				case nil:
					*p = nil
					return nil
				default:
					return fmt.Errorf("scan string list from %T", v)
				}
			})
		default:
			continue
		}
		if out == nil {
			out = slices.Clone(dest)
		}
		out[i] = target
	}
	if out != nil {
		return out
	}
	return dest
}

type scanFunc func(any) error

func (fn scanFunc) Scan(v any) error { return fn(v) }

func scanTime(out *time.Time, value any) error {
	switch value := value.(type) {
	case time.Time:
		*out = value.UTC()
		return nil
	case string:
		var err error
		if len(value) == len(time.DateOnly) {
			*out, err = time.Parse(time.DateOnly, value)
			return err
		}
		*out, err = time.Parse(clockLayout, value)
		return err
	default:
		return fmt.Errorf("scan UTC timestamp from %T", value)
	}
}

func RowTo[T any](r Row) (T, error) {
	var value T
	err := r.Scan(&value)
	return value, err
}

func CollectRows[T any](rows Rows, scan func(CollectableRow) (T, error)) ([]T, error) {
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func sqliteCode(err error) int {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code()
	}
	return 0
}

func IsUniqueViolation(err error) bool {
	code := sqliteCode(err)
	return code == sqlite3.SQLITE_CONSTRAINT_UNIQUE || code == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY
}

func IsConstraintViolation(err error) bool {
	return sqliteCode(err)&0xff == sqlite3.SQLITE_CONSTRAINT
}

func (p *pool) writeRows(ctx context.Context, query string, args ...any) (Rows, error) {
	if p.writer == nil {
		return nil, errReadOnly
	}
	return queryRows(ctx, p.writer, query, args)
}

func IsBusy(err error) bool {
	code := sqliteCode(err) & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}
