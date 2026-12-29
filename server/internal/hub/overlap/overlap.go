// Package overlap is the hub's side of an overlapped switch (internal/hubedge "drain"): whether a new build may take
// over while the one serving finishes its requests, and how a drained slot stops so that it can.
//
// Two hub processes share one database while they overlap: the new one serves new requests, the drained one finishes
// the requests it already had. SQLite coordinates the two (WAL, busy timeout); what must not differ is the schema both
// read and write. So a build overlaps only when it would apply no migration to that database: exactly the migrations it
// carries are the ones the database recorded. Anything else (a migration, a database recorded by a newer build, an
// error while telling) keeps the strict order, the old process stopped whole before the new one migrates and starts.
//
// What only one hub may hold stays single across the overlap: the drained slot gives up the database writer's lock,
// the machines, the manager, the WebSockets and the bus before it says drained, and the next slot takes them only then.
package overlap

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/hubedge"
)

// Env set to 0 turns overlapped switches off: the edge releases the serving slot first, as before them.
const Env = "PERSONA_HUB_OVERLAP"

// drainWait bounds a drained slot's requests in flight (a variable for the tests).
var drainWait = hubedge.DrainWait

// Check is a standby slot's database check: the hub database at path is readable without changing it (db.Check), and
// unchanged says whether this build would apply no migration to it, so the slot serving now may be drained beside it.
// An error is the check failing; unchanged is false whenever it cannot be told.
func Check(ctx context.Context, path string) (unchanged bool, err error) {
	if err := db.Check(ctx, path); err != nil {
		return false, err
	}
	carried, err := carried(ctx)
	if err != nil {
		return false, nil
	}
	recorded, err := migrations(ctx, path, true)
	if err != nil {
		return false, nil
	}
	return slices.Equal(carried, recorded), nil
}

// carried is the hub migrations this build would apply to an empty database: a scratch one gets them all and says
// which (the migration set itself is the db package's own).
func carried(ctx context.Context) ([]string, error) {
	dir, err := os.MkdirTemp("", "persona-schema-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "hub.sqlite")
	scratch, err := hubstore.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	scratch.Close()
	return migrations(ctx, path, false)
}

// migrations is what schema_migrations records for the hub part of the database at path, "<version> <name>" in
// version order; readOnly opens it without any write (the serving slot's database).
func migrations(ctx context.Context, path string, readOnly bool) ([]string, error) {
	open := db.Attach
	if readOnly {
		open = db.AttachReadOnly
	}
	d, err := open(ctx, path, db.HubSet)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	rows, err := d.Query(ctx, `SELECT version, name FROM schema_migrations WHERE part = 'hub' ORDER BY version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var version int64
		var name string
		if err := rows.Scan(&version, &name); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprintf("%d %s", version, name))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("no hub migration recorded")
	}
	return out, nil
}

// StopHTTP stops the hub's HTTP servers once their listeners are closed. A slot the edge releases (and a hub serving by
// itself) cancels the requests' context and gives them the shutdown step's budget, as a planned stop does. A drained
// slot (draining: hubedge.Slot.Draining) leaves the requests in flight their context: they run on beside the next slot
// for up to hubedge.DrainWait, the context ends after them, and the channel returned closes then (Handover waits for
// it). It is closed at once when nothing drains.
func StopHTTP(servers []*http.Server, draining bool, cancel context.CancelFunc, step func(func(context.Context) error),
	logf func(string, ...any)) <-chan struct{} {
	ended := make(chan struct{})
	shutdown := func(ctx context.Context) error {
		var wg sync.WaitGroup
		for _, srv := range servers {
			wg.Go(func() {
				if err := srv.Shutdown(ctx); err != nil {
					logf("shutdown HTTP server: %v", err)
					_ = srv.Close()
				}
			})
		}
		wg.Wait()
		return ctx.Err()
	}
	if !draining {
		cancel()
		step(shutdown)
		close(ended)
		return ended
	}
	go func() {
		defer close(ended)
		defer cancel()
		ctx, stop := context.WithTimeout(context.Background(), drainWait)
		defer stop()
		start := time.Now()
		if err := shutdown(ctx); err != nil {
			logf("hub: the requests still in flight after %s were cut: %v", drainWait, err)
			return
		}
		logf("hub: the requests in flight finished after %s", time.Since(start).Round(time.Millisecond))
	}()
	return ended
}

// Handover ends a drained slot's stop: everything but the database has stopped (the machines handed over, the
// manager and the WebSockets gone), so the database writer's lock goes (release), the edge hears drained
// (hubedge.Slot.Drained) and activates the next slot, and this one waits for its requests in flight (requests, from
// StopHTTP) before it closes the database. Nothing for a slot that is not draining.
func Handover(draining bool, release, drained func(), requests <-chan struct{}, logf func(string, ...any)) {
	if !draining {
		return
	}
	release()
	drained()
	logf("hub: handed over to the next slot; finishing the requests in flight (up to %s)", drainWait)
	if requests != nil {
		<-requests
	}
}
