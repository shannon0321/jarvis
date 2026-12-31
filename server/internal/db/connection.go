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
	return &rows{Rows: r}, nil
}

func bindArgs(args []any) ([]any, error) {
	var out []any
	for i, arg := range args {
		var value any
		switch a := arg.(type) {
		case time.Time:
			value = formatClockTime(a)
		case *time.Time:
			if a != nil {
				value = formatClockTime(*a)
			}
		case json.RawMessage:
			if a != nil {
				value = string(a)
			}
		case []time.Time:
			values := make([]string, len(a))
			for j, moment := range a {
				values[j] = formatClockTime(moment)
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

func (r row) Scan(dest ...any) error { return r.Row.Scan(scanTargets(nil, dest)...) }

type errorRow struct{ err error }

func (r errorRow) Scan(...any) error { return r.err }

type rows struct {
	*sql.Rows
	targets []any
}

func (r *rows) Scan(dest ...any) error {
	targets := scanTargets(r.targets, dest)
	if len(targets) > 0 && &targets[0] != &dest[0] {
		r.targets = targets
	}
	return r.Rows.Scan(targets...)
}

func scanTargets(buf, dest []any) []any {
	var out []any
	for i, p := range dest {
		var target any
		switch p := p.(type) {
		case *time.Time:
			target = timeScanner{out: p}
		case **time.Time:
			target = nullTimeScanner{out: p}
		case *json.RawMessage:
			target = rawJSONScanner{out: p}
		case *[]string:
			target = stringSliceScanner{out: p}
		default:
			continue
		}
		if out == nil {
			if cap(buf) >= len(dest) {
				out = buf[:len(dest)]
			} else {
				out = make([]any, len(dest))
			}
			copy(out, dest)
		}
		out[i] = target
	}
	if out != nil {
		return out
	}
	return dest
}

type timeScanner struct{ out *time.Time }

func (s timeScanner) Scan(v any) error { return scanTime(s.out, v) }

type nullTimeScanner struct{ out **time.Time }

func (s nullTimeScanner) Scan(v any) error {
	if v == nil {
		*s.out = nil
		return nil
	}
	var t time.Time
	if err := scanTime(&t, v); err != nil {
		return err
	}
	*s.out = &t
	return nil
}

type rawJSONScanner struct{ out *json.RawMessage }

func (s rawJSONScanner) Scan(v any) error {
	switch v := v.(type) {
	case string:
		*s.out = json.RawMessage(v)
	case []byte:
		*s.out = append((*s.out)[:0], v...)
	case nil:
		*s.out = nil
	default:
		return fmt.Errorf("scan JSON from %T", v)
	}
	return nil
}

type stringSliceScanner struct{ out *[]string }

func (s stringSliceScanner) Scan(v any) error {
	switch v := v.(type) {
	case string:
		return json.Unmarshal([]byte(v), s.out)
	case []byte:
		return json.Unmarshal(v, s.out)
	case nil:
		*s.out = nil
		return nil
	default:
		return fmt.Errorf("scan string list from %T", v)
	}
}

func scanTime(out *time.Time, value any) error {
	switch value := value.(type) {
	case time.Time:
		*out = value.UTC()
		return nil
	case string:
		if t, ok := parseClockTime(value); ok {
			*out = t
			return nil
		}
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

// formatClockTime formats t in UTC using clockLayout ("2006-01-02T15:04:05.000000000Z")
// without format-string interpretation for ordinary 4-digit years.
func formatClockTime(t time.Time) string {
	u := t.UTC()
	year, month, day := u.Date()
	if year < 0 || year > 9999 {
		return u.Format(clockLayout)
	}
	hour, minute, sec := u.Clock()
	nsec := u.Nanosecond()
	var buf [30]byte
	buf[0] = byte('0' + year/1000)
	buf[1] = byte('0' + (year/100)%10)
	buf[2] = byte('0' + (year/10)%10)
	buf[3] = byte('0' + year%10)
	buf[4] = '-'
	buf[5] = byte('0' + int(month)/10)
	buf[6] = byte('0' + int(month)%10)
	buf[7] = '-'
	buf[8] = byte('0' + day/10)
	buf[9] = byte('0' + day%10)
	buf[10] = 'T'
	buf[11] = byte('0' + hour/10)
	buf[12] = byte('0' + hour%10)
	buf[13] = ':'
	buf[14] = byte('0' + minute/10)
	buf[15] = byte('0' + minute%10)
	buf[16] = ':'
	buf[17] = byte('0' + sec/10)
	buf[18] = byte('0' + sec%10)
	buf[19] = '.'
	for i := 28; i >= 20; i-- {
		buf[i] = byte('0' + nsec%10)
		nsec /= 10
	}
	buf[29] = 'Z'
	return string(buf[:])
}

// parseClockTime parses canonical 30-byte UTC timestamps ("2006-01-02T15:04:05.000000000Z")
// directly; non-canonical values fall back to time.Parse.
func parseClockTime(s string) (time.Time, bool) {
	if len(s) != 30 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[19] != '.' || s[29] != 'Z' {
		return time.Time{}, false
	}
	year, ok1 := parseDigits(s[0:4])
	month, ok2 := parseDigits(s[5:7])
	day, ok3 := parseDigits(s[8:10])
	hour, ok4 := parseDigits(s[11:13])
	minute, ok5 := parseDigits(s[14:16])
	sec, ok6 := parseDigits(s[17:19])
	nsec, ok7 := parseDigits(s[20:29])
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
		return time.Time{}, false
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || sec > 59 {
		return time.Time{}, false
	}
	t := time.Date(year, time.Month(month), day, hour, minute, sec, nsec, time.UTC)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return time.Time{}, false
	}
	return t, true
}

func parseDigits(s string) (int, bool) {
	n := 0
	for i := range len(s) {
		c := s[i] - '0'
		if c > 9 {
			return 0, false
		}
		n = n*10 + int(c)
	}
	return n, true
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
