// Package dirwatch watches directories through fsnotify and gives back every descriptor of its watches when it
// closes. Every fsnotify watcher in the server goes through it.
//
// fsnotify's kqueue backend (macOS and the BSDs) holds a descriptor for each watched directory and for every file and
// subdirectory in it. Its Close marks the watcher closed before it removes the watches, and Remove returns at once on
// a closed watcher (fsnotify 1.9.0), so a watcher closed with its watches in place leaves all of them open: a node that
// watched agy conversations for a day held 879 of them. Close here removes each directory it added first, which
// releases the directory's descriptor and its entries' on every backend.
package dirwatch

import (
	"sync"

	"github.com/fsnotify/fsnotify"
)

// Event is a change a watcher reports, Remove and Rename the ones that end a watch of its path.
type Event = fsnotify.Event

const (
	Create = fsnotify.Create
	Remove = fsnotify.Remove
	Rename = fsnotify.Rename
)

// Watcher is an fsnotify watcher that removes what it watches before it closes.
type Watcher struct {
	Events <-chan Event
	Errors <-chan error

	w     *fsnotify.Watcher
	mu    sync.Mutex
	paths []string
}

// New starts a watcher that watches nothing yet.
func New() (*Watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &Watcher{Events: w.Events, Errors: w.Errors, w: w}, nil
}

// Add watches path: the changes of a directory's entries, or of a file.
func (w *Watcher) Add(path string) error {
	if err := w.w.Add(path); err != nil {
		return err
	}
	w.mu.Lock()
	w.paths = append(w.paths, path)
	w.mu.Unlock()
	return nil
}

// Close removes every path added, the last first, then closes the watcher; Events and Errors close once its reader
// has stopped. A path whose watch already ended (it was removed or renamed away) is skipped.
func (w *Watcher) Close() error {
	w.mu.Lock()
	paths := w.paths
	w.paths = nil
	w.mu.Unlock()
	for i := len(paths) - 1; i >= 0; i-- {
		_ = w.w.Remove(paths[i])
	}
	return w.w.Close()
}
