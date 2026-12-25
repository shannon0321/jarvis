package agyruntime

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A save takes a snapshot under the runtime's lock; the write and its fsyncs
// run under the writer's own lock, so a write in progress holds up neither the
// next save nor what reads the sessions meanwhile (an approval), and the next
// write puts the newest snapshot in State.
func TestASlowStateWriteHoldsUpNeitherSavesNorReaders(t *testing.T) {
	state := filepath.Join(t.TempDir(), "sessions.json")
	r := newTestRuntime(t, RuntimeConfig{State: state})
	r.state.mu.Lock() // a write in progress
	for i := range 3 {
		if err := r.update(row{sessionRow: sessionRow{SessionID: "agy-a", Title: fmt.Sprint("title ", i)}}); err != nil {
			t.Fatal(err)
		}
	}
	r.mu.Lock()
	title := r.sessions["agy-a"].Title
	r.mu.Unlock()
	if title != "title 2" {
		t.Fatalf("session read during a write = %q", title)
	}
	if _, err := os.Stat(state); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("State was written beside a write in progress: %v", err)
	}
	r.state.mu.Unlock()
	if err := r.syncState(); err != nil {
		t.Fatal(err)
	}
	rows, err := r.readInventory()
	if err != nil || rows["agy-a"].Title != "title 2" {
		t.Fatalf("State = %+v (%v), want the newest snapshot", rows["agy-a"], err)
	}
}

// A runner that starts draining puts the snapshots it took before in State
// and writes none afterwards: the next generation's rows stand.
func TestDrainingWritesTheEarlierSnapshotsAndNoneAfter(t *testing.T) {
	state := filepath.Join(t.TempDir(), "sessions.json")
	r := newTestRuntime(t, RuntimeConfig{State: state})
	r.state.mu.Lock() // the save below waits for Drain, not for a writer
	if err := r.update(row{sessionRow: sessionRow{SessionID: "agy-a", Title: "before"}}); err != nil {
		t.Fatal(err)
	}
	r.state.mu.Unlock()
	r.Drain(true)
	rows, err := r.readInventory()
	if err != nil || rows["agy-a"].Title != "before" {
		t.Fatalf("State after Drain = %+v (%v)", rows, err)
	}
	if err := r.update(row{sessionRow: sessionRow{SessionID: "agy-a", Title: "after"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.syncState(); err != nil {
		t.Fatal(err)
	}
	if rows, err := r.readInventory(); err != nil || rows["agy-a"].Title != "before" {
		t.Fatalf("a draining runner wrote State: %+v (%v)", rows, err)
	}
}

// A write that fails keeps its snapshot: the next sync puts it in State.
func TestAFailedStateWriteIsRetriedWithTheNewestSnapshot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	state := filepath.Join(dir, "sessions.json")
	r := newTestRuntime(t, RuntimeConfig{State: state, Logf: t.Logf})
	r.state.mu.Lock()
	if err := r.update(row{sessionRow: sessionRow{SessionID: "agy-a", Title: "kept"}}); err != nil {
		t.Fatal(err)
	}
	r.state.mu.Unlock()
	if err := r.syncState(); err == nil {
		t.Fatal("a write into a missing directory succeeded")
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.syncState(); err != nil {
		t.Fatal(err)
	}
	if rows, err := r.readInventory(); err != nil || rows["agy-a"].Title != "kept" {
		t.Fatalf("State after the retry = %+v (%v)", rows, err)
	}
}
