package modelcatalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	catalogFreshFor = 15 * time.Minute
	catalogKeepFor  = 24 * time.Hour
	refreshBackoff  = 30 * time.Second
)

type catalogEntry struct {
	Revision string
	At       time.Time
	Catalog  proto.LauncherModels
}

type catalogFlight struct {
	done    chan struct{}
	catalog proto.LauncherModels
	err     error
}

type catalogSlot struct {
	entry     catalogEntry
	lastError time.Time
	lastErr   error
	flight    *catalogFlight
}

// Cache keeps the last successful catalog for each discovery source.
type Cache struct {
	warming atomic.Bool
	dir     string
	now     func() time.Time
	logf    func(string, ...any)
	mu      sync.Mutex
	slots   map[string]*catalogSlot
}

func NewCache(dir string, now func() time.Time, logf func(string, ...any)) *Cache {
	return &Cache{dir: dir, now: now, logf: logf, slots: make(map[string]*catalogSlot)}
}

func (c *Cache) path(key string) string {
	return filepath.Join(c.dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))))
}

func (c *Cache) slot(key string) *catalogSlot {
	if s := c.slots[key]; s != nil {
		return s
	}
	s := &catalogSlot{}
	if c.dir != "" {
		if raw, err := os.ReadFile(c.path(key)); err == nil {
			var entry catalogEntry
			if json.Unmarshal(raw, &entry) == nil {
				s.entry = entry
			}
		}
	}
	c.slots[key] = s
	return s
}

func (c *Cache) Peek(key, revision string, fresh bool) (proto.LauncherModels, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.slot(key).entry
	maxAge := catalogKeepFor
	if fresh {
		maxAge = catalogFreshFor
	}
	return e.Catalog, e.Revision == revision && len(e.Catalog.Models) != 0 && c.now().Sub(e.At) < maxAge
}

// Last returns the last catalog when the current revision cannot be checked.
func (c *Cache) Last(key string) (proto.LauncherModels, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	saved := c.slot(key).entry.Catalog
	return saved, len(saved.Models) != 0
}

// Read serves a saved catalog during revalidation, and one of any age while its source has no answer (Antigravity's driver
// knows its models only once a session has opened). An explicit refresh waits for the current result.
// Each revision has one independently bounded probe, even if all of its callers disconnect.
func (c *Cache) Read(ctx context.Context, key, revision string, refresh bool, timeout time.Duration,
	probe func(context.Context, bool) (proto.LauncherModels, error),
) (proto.LauncherModels, error) {
	return c.read(ctx, key, revision, refresh, false, timeout, probe)
}

// Reprobe checks an unlisted selection against a fresh catalog. Recent results
// and the failure backoff cover every model on this launcher.
func (c *Cache) Reprobe(ctx context.Context, key, revision string, timeout time.Duration,
	probe func(context.Context, bool) (proto.LauncherModels, error),
) (proto.LauncherModels, error) {
	return c.read(ctx, key, revision, true, true, timeout, probe)
}

func (c *Cache) read(ctx context.Context, key, revision string, refresh, reprobe bool, timeout time.Duration,
	probe func(context.Context, bool) (proto.LauncherModels, error),
) (proto.LauncherModels, error) {
	c.mu.Lock()
	s := c.slot(key)
	if s.entry.Revision != revision {
		// A probe of the previous configuration can still answer its callers.
		// Its completion cannot overwrite a different configuration's catalog.
		s.flight = nil
		s.entry = catalogEntry{Revision: revision}
		s.lastError = time.Time{}
		s.lastErr = nil
	}
	saved := s.entry.Catalog
	now := c.now()
	usable := len(saved.Models) != 0 && now.Sub(s.entry.At) < catalogKeepFor
	backingOff := now.Sub(s.lastError) < refreshBackoff
	if !refresh && usable && (now.Sub(s.entry.At) < catalogFreshFor || backingOff) ||
		reprobe && len(saved.Models) != 0 && (now.Sub(s.entry.At) < refreshBackoff || backingOff) {
		c.mu.Unlock()
		return saved, nil
	}
	if (!refresh || reprobe) && len(saved.Models) == 0 && backingOff && s.lastErr != nil {
		err := s.lastErr
		c.mu.Unlock()
		return proto.LauncherModels{}, err
	}
	if reprobe && len(saved.Models) == 0 && !s.entry.At.IsZero() && now.Sub(s.entry.At) < refreshBackoff {
		c.mu.Unlock()
		return proto.LauncherModels{}, nil
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return proto.LauncherModels{}, err
	}
	f := s.flight
	if f == nil {
		f = &catalogFlight{done: make(chan struct{})}
		s.flight = f
		go c.run(context.WithoutCancel(ctx), key, s, f, refresh || usable, timeout, probe)
	}
	c.mu.Unlock()
	if usable && !refresh && ctx.Value(warmKey{}) == nil {
		return saved, nil
	}
	select {
	case <-ctx.Done():
		return proto.LauncherModels{}, ctx.Err()
	case <-f.done:
		if f.err != nil && !refresh && len(saved.Models) != 0 {
			return saved, nil // older than a day, but nobody can say better now
		}
		return f.catalog, f.err
	}
}

func (c *Cache) run(ctx context.Context, key string, s *catalogSlot, f *catalogFlight, refresh bool, timeout time.Duration,
	probe func(context.Context, bool) (proto.LauncherModels, error),
) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	f.catalog, f.err = probe(ctx, refresh)
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(f.done)
	if s.flight != f {
		return
	}
	s.flight = nil
	if f.err != nil {
		s.lastError = c.now()
		s.lastErr = f.err
		return
	}
	s.lastError = time.Time{}
	s.lastErr = nil
	if len(f.catalog.Models) == 0 {
		// A successful empty response must not keep offering obsolete models.
		s.entry.At, s.entry.Catalog = c.now(), proto.LauncherModels{}
		if c.dir != "" {
			if err := os.Remove(c.path(key)); err != nil && !os.IsNotExist(err) {
				c.logf("remove launcher model catalog: %v", err)
			}
		}
		return
	}
	s.entry.At, s.entry.Catalog = c.now(), f.catalog
	if c.dir != "" {
		if err := c.save(key, s.entry); err != nil {
			c.logf("persist launcher model catalog: %v", err)
		}
	}
}

func (c *Cache) save(key string, e catalogEntry) error {
	if err := os.MkdirAll(c.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(c.dir, ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(e)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), c.path(key))
}

type warmKey struct{}

// Warm staggers sweeps by machine. A stale background read waits for
// revalidation before progressing to the next launcher. Foreground reads
// still return a usable catalog immediately or wait on explicit refresh.
func (c *Cache) Warm(ctx context.Context, machine string, refresh func(context.Context)) {
	jitter := time.Duration(sha256.Sum256([]byte(machine))[0]) * 50 * time.Millisecond
	timer := time.NewTimer(5*time.Second + jitter)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if c.warming.CompareAndSwap(false, true) {
				refresh(context.WithValue(ctx, warmKey{}, true))
				c.warming.Store(false)
			}
			timer.Reset(catalogFreshFor + jitter)
		}
	}
}
