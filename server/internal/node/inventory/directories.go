// Package inventory publishes immutable directory snapshots. File sizes and
// modification times are checked separately because appends do not touch directories.
package inventory

import (
	"golang.org/x/sync/singleflight"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

func Physical(home string) string {
	if real, err := filepath.EvalSymlinks(home); err == nil {
		return real
	}
	return filepath.Clean(home)
}

type directory struct {
	info  os.FileInfo
	at    time.Time
	names []os.DirEntry
}

type Directories struct {
	mu    sync.Mutex
	cache map[string]directory
	loads singleflight.Group
	swept time.Time
}

func (d *Directories) read(path string, typ fs.FileMode, now time.Time) []os.DirEntry {
	if typ.IsRegular() {
		return nil
	}
	value, _, _ := d.loads.Do(path, func() (any, error) {
		st, err := os.Stat(path)
		if err != nil || !st.IsDir() {
			return []os.DirEntry(nil), nil
		}
		d.mu.Lock()
		old := d.cache[path]
		d.mu.Unlock()
		if old.info != nil && now.Sub(old.at) < time.Minute && os.SameFile(st, old.info) && st.ModTime().Equal(old.info.ModTime()) {
			return old.names, nil
		}
		names, err := os.ReadDir(path)
		if err == nil {
			d.mu.Lock()
			if d.cache == nil {
				d.cache = make(map[string]directory)
			}
			if now.Sub(d.swept) >= time.Minute {
				for k, v := range d.cache {
					if now.Sub(v.at) > 2*time.Minute {
						delete(d.cache, k)
					}
				}
				d.swept = now
			}
			d.cache[path] = directory{st, now, names}
			d.mu.Unlock()
		}
		return names, nil
	})
	return value.([]os.DirEntry)
}
