package folderaccess

import (
	"context"
	"errors"
	"io/fs"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// A read macOS keeps waiting holds its folder back: every caller is told after Wait, one read is out however many ask,
// and once it answers the folder is read afresh.
func TestAHeldReadIsOneForAllWhoAsk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var reads atomic.Int32
		g := New(func(string) error {
			reads.Add(1)
			<-release
			return nil
		}, Wait)
		begun := time.Now()
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if held, err := g.Held(context.Background(), "/w"); !held || err != nil {
					t.Errorf("held %t, %v", held, err)
				}
			})
		}
		wg.Wait()
		if waited := time.Since(begun); waited != Wait || reads.Load() != 1 {
			t.Errorf("waited %s for %d reads, want %s for one", waited, reads.Load(), Wait)
		}
		close(release)
		synctest.Wait()
		if held, err := g.Held(context.Background(), "/w"); held || err != nil || reads.Load() != 2 {
			t.Errorf("after the answer: held %t, %v, %d reads", held, err, reads.Load())
		}
	})
}

// The gate distinguishes a privacy refusal from the other lookup errors.
func TestOnlyAHeldOrRefusedReadHoldsTheFolderBack(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		held bool
	}{
		{"listed", nil, false},
		{"gone", fs.ErrNotExist, false},
		{"not the node's to read", &fs.PathError{Op: "open", Path: "/w", Err: syscall.EACCES}, false},
		{"refused by macOS", &fs.PathError{Op: "open", Path: "/w", Err: syscall.EPERM}, true},
	} {
		g := New(func(string) error { return c.err }, time.Minute)
		wantErr := c.err
		if c.held {
			wantErr = nil
		}
		if held, err := g.Held(context.Background(), "/w"); held != c.held || err != wantErr {
			t.Errorf("%s: held %t, %v", c.name, held, err)
		}
	}
	var none *Gate
	if held, err := none.Held(context.Background(), "/w"); held || err != nil {
		t.Errorf("no gate: held %t, %v", held, err)
	}
}

func TestACallerThatGivesUpIsNotToldTheFolderIsHeld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		g := New(func(string) error { <-release; return nil }, Wait)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if held, err := g.Held(ctx, "/w"); held || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("held %t, %v", held, err)
		}
		close(release)
		synctest.Wait()
	})
}

func TestList(t *testing.T) {
	if err := List(t.TempDir()); err != nil {
		t.Errorf("an empty folder: %v", err)
	}
	if err := List(t.TempDir() + "/none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing folder: %v", err)
	}
}
