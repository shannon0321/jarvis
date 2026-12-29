// Package hubstore owns SQL queries for the Hub's SQLite tables.
package hubstore

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// Store wraps a Hub SQLite database and exposes only Hub-owned table methods.
type Store struct {
	*db.DB
}

// New wraps an existing Hub *db.DB.
func New(d *db.DB) *Store {
	if d == nil {
		return nil
	}
	return &Store{DB: d}
}

// Open opens and migrates a Hub SQLite database.
func Open(ctx context.Context, path string) (*Store, error) {
	d, err := db.Open(ctx, path, db.HubSet)
	if err != nil {
		return nil, err
	}
	return New(d), nil
}

// Attach opens an existing Hub SQLite database without applying migrations.
func Attach(ctx context.Context, path string) (*Store, error) {
	d, err := db.Attach(ctx, path, db.HubSet)
	if err != nil {
		return nil, err
	}
	return New(d), nil
}

// AttachReadOnly opens an existing Hub SQLite database in read-only mode.
func AttachReadOnly(ctx context.Context, path string) (*Store, error) {
	d, err := db.AttachReadOnly(ctx, path, db.HubSet)
	if err != nil {
		return nil, err
	}
	return New(d), nil
}
