// Package dirmemo remembers that a key was looked up in a set of directories, for as long as the directories are as
// they were. Creating, removing or renaming a file in a directory moves the directory's modification time, so what a
// lookup found there (nothing, or a path) still holds while neither the directories nor their subdirectories moved:
// a list that looks up each of its rows every second reads the directories once a period instead of once per row.
package dirmemo

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Clock is the time looks and lookups are dated by.
type Clock interface{ Now() time.Time }

// settle is how long a directory must not have moved before a look trusts it: a change within it may be followed by
// another one its modification time, on a coarse clock, does not tell apart.
const settle = time.Second

// Look is one look at the directories.
type Look struct {
	at      time.Time
	stamp   string // the directories' and their subdirectories' paths and modification times
	settled bool   // none of them moved within settle before the look
}

// Memo remembers lookups by key.
type Memo struct {
	clock Clock
	ttl   time.Duration // the longest a lookup is trusted
	every time.Duration // how long one look serves every key
	mu    sync.Mutex
	look  Look
	keys  map[string]Look
}

// New is a memo whose lookups hold at most ttl, with the directories looked at again at most every period.
func New(clock Clock, ttl, every time.Duration) *Memo {
	return &Memo{clock: clock, ttl: ttl, every: every, keys: map[string]Look{}}
}

// Fresh reports whether key's last lookup was made in the directories as they still are, within ttl. It returns the
// look a new lookup is recorded under (Looked). dirs names the directories, and is asked once a period. A nil memo
// remembers nothing.
func (m *Memo) Fresh(key string, dirs func() []string) (bool, Look) {
	if m == nil {
		return false, Look{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	look := m.current(dirs)
	last, ok := m.keys[key]
	return ok && last.stamp == look.stamp && look.at.Sub(last.at) < m.ttl, look
}

// Looked records a lookup of key made after look was taken (Fresh). Nothing is kept from a look at directories that
// were still moving.
func (m *Memo) Looked(key string, look Look) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !look.settled || look.stamp != m.look.stamp {
		delete(m.keys, key)
		return
	}
	m.keys[key] = look
}

// Stamp is the directories' stamp as of the current look: it changes when a file appears in one of them.
func (m *Memo) Stamp(dirs func() []string) string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current(dirs).stamp
}

// current is the look of the last period, or a new one. m.mu is held.
func (m *Memo) current(dirs func() []string) Look {
	now := m.clock.Now()
	if !m.look.at.IsZero() && !now.Before(m.look.at) && now.Sub(m.look.at) < m.every {
		return m.look
	}
	m.look = take(dirs(), now)
	for key, look := range m.keys { // lookups past ttl go with the look that outlived them
		if now.Sub(look.at) >= m.ttl || now.Before(look.at) {
			delete(m.keys, key)
		}
	}
	return m.look
}

// take looks at dirs and their subdirectories: one listing of each directory and a stat of each subdirectory.
func take(dirs []string, now time.Time) Look {
	h := fnv.New128a()
	var newest int64
	add := func(path string, info os.FileInfo) {
		mtime := info.ModTime().UnixNano()
		newest = max(newest, mtime)
		fmt.Fprint(h, path)
		h.Write(binary.LittleEndian.AppendUint64(nil, uint64(mtime)))
	}
	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil {
			fmt.Fprint(h, dir, err != nil) // a directory that is not there yet: its creation moves the stamp
			continue
		}
		add(dir, info)
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if info, err := entry.Info(); err == nil {
				add(filepath.Join(dir, entry.Name()), info)
			}
		}
	}
	return Look{at: now, stamp: string(h.Sum(nil)), settled: newest < now.Add(-settle).UnixNano()}
}
