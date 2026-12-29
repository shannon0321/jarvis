package db

import (
	"context"
	"errors"
	"slices"
)

type Statement struct {
	sql   string
	args  []any
	after func(Result) error
}

type Batch struct{ statements []*Statement }

func (b *Batch) Queue(q string, args ...any) *Statement {
	s := &Statement{sql: q, args: args}
	b.statements = append(b.statements, s)
	return s
}

func (s *Statement) Exec(after func(Result) error) { s.after = after }

func (b *Batch) Run(ctx context.Context, tx *Tx) error {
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

// WriteAll amortizes one commit over all writes. A constraint failure is
// isolated to its sample by replaying the transaction with per-sample savepoints.
func (d *DB) WriteAll(ctx context.Context, n int, queue func(*Batch, int)) (rejected []error, err error) {
	if n == 0 {
		return nil, nil
	}
	err = d.Transaction(ctx, func(tx *Tx) error {
		b := &Batch{}
		for i := range n {
			queue(b, i)
		}
		return b.Run(ctx, tx)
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
			b := &Batch{}
			queue(b, i)
			rejected[i] = b.Run(ctx, tx)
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
