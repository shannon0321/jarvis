package db

import (
	"context"
	"errors"
	"slices"
)

type statement struct {
	sql   string
	args  []any
	after func(Result) error
}

type batch struct{ statements []*statement }

func (b *batch) Queue(q string, args ...any) *statement {
	s := &statement{sql: q, args: args}
	b.statements = append(b.statements, s)
	return s
}

func (s *statement) Exec(after func(Result) error) { s.after = after }

func (b *batch) run(ctx context.Context, tx *Tx) error {
	for _, s := range b.statements {
		r, err := tx.Exec(ctx, s.sql, s.args...)
		if err == nil && s.after != nil {
			err = s.after(r)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// writeAll amortizes one commit over all writes. A constraint failure is
// isolated to its sample by replaying the transaction with per-sample savepoints.
func (d *DB) writeAll(ctx context.Context, n int, queue func(*batch, int)) (rejected []error, err error) {
	if n == 0 {
		return nil, nil
	}
	err = d.Transaction(ctx, func(tx *Tx) error {
		b := &batch{}
		for i := range n {
			queue(b, i)
		}
		return b.run(ctx, tx)
	})
	if err == nil || n == 1 || ctx.Err() != nil {
		return nil, err
	}
	rejected = make([]error, n)
	err = d.Transaction(ctx, func(tx *Tx) error {
		for i := range n {
			if _, err := tx.Exec(ctx, "SAVEPOINT sample"); err != nil {
				return err
			}
			b := &batch{}
			queue(b, i)
			rejected[i] = b.run(ctx, tx)
			if rejected[i] != nil {
				if _, err := tx.Exec(ctx, "ROLLBACK TO sample"); err != nil {
					return errors.Join(rejected[i], err)
				}
			}
			if _, err := tx.Exec(ctx, "RELEASE sample"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || !slices.ContainsFunc(rejected, func(err error) bool { return err != nil }) {
		return nil, err
	}
	return rejected, nil
}
