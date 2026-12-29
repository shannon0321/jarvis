// Package managerstore owns SQL queries for the Manager's SQLite tables.
package managerstore

import (
	"context"
	"sync/atomic"

	"github.com/shannon0321/jarvis/server/internal/db"
)

var nextPlanStoreID atomic.Uint64

// Store wraps a Manager SQLite database and exposes only Manager-owned table methods.
type Store struct {
	*db.DB
	conversations conversationFences
	planStoreID   uint64
	planGen       atomic.Uint64
}

// New wraps an existing Manager *db.DB.
func New(d *db.DB) *Store {
	if d == nil {
		return nil
	}
	return &Store{DB: d, planStoreID: nextPlanStoreID.Add(1)}
}

// Open opens and migrates a Manager SQLite database.
func Open(ctx context.Context, path string) (*Store, error) {
	d, err := db.Open(ctx, path, db.ManagerSet)
	if err != nil {
		return nil, err
	}
	return New(d), nil
}

// Attach opens an existing Manager SQLite database without applying migrations.
func Attach(ctx context.Context, path string) (*Store, error) {
	d, err := db.Attach(ctx, path, db.ManagerSet)
	if err != nil {
		return nil, err
	}
	return New(d), nil
}

// AttachReadOnly opens an existing Manager SQLite database in read-only mode.
func AttachReadOnly(ctx context.Context, path string) (*Store, error) {
	d, err := db.AttachReadOnly(ctx, path, db.ManagerSet)
	if err != nil {
		return nil, err
	}
	return New(d), nil
}

// PlanStoreID returns a process-unique identifier for this store instance so callers can key caches without interface equality.
func (d *Store) PlanStoreID() uint64 { return d.planStoreID }

// PlanVersion returns a monotonic counter bumped on every task_plans write, so the manager can cache
// planExecutionHistory and reload only when a plan changes.
func (d *Store) PlanVersion() uint64 { return d.planGen.Load() }
