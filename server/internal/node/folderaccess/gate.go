// Package folderaccess asks whether this computer lets the node read a folder, before the node or a program it starts
// there uses it. macOS holds every read of a folder under its privacy protection (Desktop, Documents, Downloads) while
// the dialog that asks for it waits on the screen, and every node update is a program it has not met
// (internal/nodesign): git, and an Agent started there, then hang until somebody answers.
package folderaccess

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"syscall"
	"time"
)

// Wait is how long a folder may take to list before the computer counts as holding it back. The manager waits 12 s for
// worktree.status.
const Wait = 5 * time.Second

// Gate asks a folder for its list, once at a time: a read that is held cannot be taken back.
type Gate struct {
	list func(dir string) error
	wait time.Duration

	mu    sync.Mutex
	reads map[string]*read
}

type read struct {
	done chan struct{}
	err  error // set before done is closed
}

// New is a gate that asks with list (List) and gives it wait.
func New(list func(dir string) error, wait time.Duration) *Gate {
	return &Gate{list: list, wait: wait, reads: map[string]*read{}}
}

// List reads dir's first entry.
func List(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Readdirnames(1); errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// Held reports that dir is kept from the node: its list did not come in time, or the system refused it. Any other
// answer is left to whoever uses the folder next. A caller that gives up first gets ctx's error. A nil gate, on a
// system that holds nothing back, reads nothing.
func (g *Gate) Held(ctx context.Context, dir string) (bool, error) {
	if g == nil {
		return false, nil
	}
	g.mu.Lock()
	r := g.reads[dir]
	if r == nil {
		r = &read{done: make(chan struct{})}
		g.reads[dir] = r
		go func() {
			r.err = g.list(dir)
			g.mu.Lock()
			delete(g.reads, dir)
			g.mu.Unlock()
			close(r.done)
		}()
	}
	g.mu.Unlock()
	wait := time.NewTimer(g.wait)
	defer wait.Stop()
	select {
	case <-r.done:
		return errors.Is(r.err, syscall.EPERM), nil
	case <-wait.C:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
