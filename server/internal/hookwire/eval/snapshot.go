package eval

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// The rules of the hooks files and of the store are compiled into one snapshot, compiled again only when a file or the
// store's revision moves: matching an invocation reads no disk.

// Where a rule comes from. At one priority built-ins run first, then the manager's and the store's, then the home's
// files, then the workspace's.
const (
	fromBuiltin = iota
	fromManager
	fromFile
	fromWorkspace
)

type rule struct {
	cfg      hookwire.RuleConfig
	builtin  func(context.Context, hookwire.Invocation) (hookwire.Decision, error)
	order    int
	priority int
	match    predicate
	key      string // the breaker's: the rule as it is written, so an edit starts it again
	revision int64  // a stored rule's definition
	tripped  string // why the store keeps a stored rule paused
}

func (r *rule) observes() bool { return r.builtin == nil && r.cfg.Observes() }

// executes: the rule runs something or rewrites what it judges, which only a trusted workspace's may.
func (r *rule) executes() bool {
	return r.cfg.Handler.Type != hookwire.Declarative || len(r.cfg.Handler.TransformPayload) != 0
}

// compile is cfg as it runs, nil when it is off or cannot run as written.
func (e *Engine) compile(cfg hookwire.RuleConfig, order int) *rule {
	switch {
	case cfg.Off():
		return nil
	case !knownMode(cfg.Mode):
		e.deps.Logf("hooks: rule %q is off: unknown mode %q", cfg.ID, cfg.Mode)
		return nil
	case cfg.Handler.Type == hookwire.HTTP && cfg.Handler.SecretRef != "" && !signs(e.deps.HTTP):
		e.deps.Logf("hooks: rejected %q: nothing here resolves its secret_ref", cfg.ID)
		return nil
	}
	match, err := compileMatcher(cfg.Match)
	if err != nil {
		e.deps.Logf("hooks: invalid matcher for %q: %v", cfg.ID, err)
		return nil
	}
	if cfg.Handler.Type == hookwire.Extension {
		order = fromManager
	}
	// Reserve the final priority for built-in execution gates that must see the final input.
	return &rule{cfg: cfg, order: order, priority: min(cfg.Priority, math.MaxInt-1), match: match, key: breakerKey(cfg)}
}

// breakerKey names a rule as it is written, so an edit starts its count again.
func breakerKey(cfg hookwire.RuleConfig) string {
	written, _ := json.Marshal(cfg)
	sum := sha256.Sum256(written)
	return cfg.ID + "\x00" + string(sum[:8])
}

func (e *Engine) compileAll(configs []hookwire.RuleConfig, order int) []*rule {
	var out []*rule
	for _, cfg := range configs {
		if r := e.compile(cfg, order); r != nil {
			out = append(out, r)
		}
	}
	return out
}

type stamp struct {
	exists bool
	size   int64
	at     time.Time
}

func stampOf(info fs.FileInfo, err error) stamp {
	if err != nil {
		return stamp{}
	}
	return stamp{true, info.Size(), info.ModTime()}
}

func (s stamp) same(t stamp) bool {
	return s.exists == t.exists && s.size == t.size && s.at.Equal(t.at)
}

// settle: a file written this recently may be written again within its modification time's granularity, so what was
// read from it is read again until it is older. It is compared with the wall clock, like the file times it reads.
const settle = 2 * time.Second

func (s stamp) recent(now time.Time) bool { return s.exists && now.Sub(s.at) < settle }

type fileSet struct {
	dir     stamp
	files   map[string]stamp
	settled bool
	rules   []*rule
	trusted []string
}

type storeSet struct {
	revision       uint64
	read           bool // at least once
	err            error
	rules          []*rule
	inboxObservers []*rule
}

type snapshot struct {
	files fileSet
	store storeSet
}

// Refresh compiles the rules again if a hooks file or the store moved since. Run calls it; a host that only matches or
// gates calls it outside its locks.
func (e *Engine) Refresh() {
	if e == nil {
		return
	}
	e.refresh.Lock()
	defer e.refresh.Unlock()
	current := e.current.Load()
	var next snapshot
	if current != nil {
		next = *current
	}
	moved := current == nil || e.filesMoved(current.files)
	if moved {
		next.files = e.readFiles()
	}
	if store := e.deps.Store; store != nil {
		if revision := store.Revision(); current == nil || !current.store.read || current.store.err != nil || current.store.revision != revision {
			next.store, moved = e.readStore(revision, next.store), true
		}
	}
	if moved {
		e.current.Store(&next)
	}
}

func (e *Engine) snapshot() *snapshot {
	if s := e.current.Load(); s != nil {
		return s
	}
	e.Refresh()
	return e.current.Load()
}

func (e *Engine) filesMoved(f fileSet) bool {
	dir := e.deps.ConfigDir
	if dir == "" {
		return false
	}
	if !f.settled || !stampOf(os.Stat(dir)).same(f.dir) {
		return true
	}
	for name, at := range f.files {
		if !stampOf(os.Lstat(filepath.Join(dir, name))).same(at) {
			return true
		}
	}
	return false
}

func (e *Engine) readFiles() fileSet {
	out := fileSet{files: map[string]stamp{}, settled: true}
	if e.deps.ConfigDir == "" {
		return out
	}
	now := time.Now()
	out.dir = stampOf(os.Stat(e.deps.ConfigDir))
	out.settled = !out.dir.recent(now)
	root, err := os.OpenRoot(e.deps.ConfigDir)
	if err != nil {
		e.logConfig(e.deps.ConfigDir, err)
		return out
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		e.logConfig(e.deps.ConfigDir, err)
		return out
	}
	var configs []hookwire.RuleConfig
	for _, file := range entries {
		if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		at := stampOf(root.Lstat(file.Name()))
		out.files[file.Name()] = at
		out.settled = out.settled && !at.recent(now)
		rules, trusted := e.readConfig(root, file.Name())
		configs = append(configs, rules...)
		out.trusted = append(out.trusted, absolute(trusted)...)
	}
	out.rules = e.compileAll(configs, fromFile)
	return out
}

// readStore compiles the store's rules at revision. One that cannot be read keeps the last read, and is read again.
func (e *Engine) readStore(revision uint64, last storeSet) storeSet {
	stored, err := e.deps.Store.Rules()
	if err != nil {
		e.deps.Logf("hooks: the stored rules: %v", err)
		last.err = err
		return last
	}
	rules := e.compileStored(stored)
	for _, r := range rules {
		e.breaker.stored(r.key, r.tripped != "")
	}
	var observers []*rule
	for _, r := range rules {
		if inboxObserver(r) && r.tripped == "" {
			observers = append(observers, r)
		}
	}
	sortRules(observers)
	return storeSet{revision: revision, read: true, rules: rules, inboxObservers: observers}
}

func (e *Engine) compileStored(stored []Stored) []*rule {
	var out []*rule
	for _, s := range stored {
		if s.Rule.Event == hookwire.InboxReceived && s.Rule.Observes() &&
			(CheckEvent(s.Rule) != nil || checkHandler(s.Rule) != nil) {
			continue
		}
		if r := e.compile(s.Rule, fromManager); r != nil {
			r.revision, r.tripped = s.Revision, s.Tripped
			out = append(out, r)
		}
	}
	return out
}

type workspace struct {
	at      stamp
	settled bool
	rules   []*rule
}

// workspacesMost bounds the workspaces whose rules are kept compiled.
const workspacesMost = 64

// workspaceRules are the rules of dir's own hooks file, compiled again when it moves.
func (e *Engine) workspaceRules(dir string) []*rule {
	name := filepath.Join(".persona", "hooks.json")
	at := stampOf(os.Lstat(filepath.Join(dir, name)))
	e.places.Lock()
	defer e.places.Unlock()
	if w := e.places.kept[dir]; w != nil && w.settled && w.at.same(at) {
		return w.rules
	}
	w := &workspace{at: at, settled: !at.recent(time.Now())}
	if at.exists {
		root, err := os.OpenRoot(dir)
		if err != nil {
			e.logConfig(dir, err)
			return nil
		}
		defer root.Close()
		configs, _ := e.readConfig(root, name)
		w.rules = e.compileAll(configs, fromWorkspace)
	}
	if e.places.kept == nil || len(e.places.kept) >= workspacesMost {
		e.places.kept = map[string]*workspace{}
	}
	e.places.kept[dir] = w
	return w.rules
}
