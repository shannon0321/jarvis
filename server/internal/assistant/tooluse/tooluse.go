// Package tooluse records how the assistant's conversations use their tools, with no argument value in it: how often
// each tool is called on each runtime (the usage that orders the core tools). The assistant Service lends it what it
// needs through Host.
package tooluse

import (
	"context"
	"sync"
	"time"
)

// The stored values, in the assistant's settings.
const (
	UsageKey = "assistant.tool_usage" // calls per day, runtime and tool
)

const (
	// Window is how long usage is kept.
	Window = 30 * 24 * time.Hour
)

// Host is what the package takes from the assistant Service.
type Host struct {
	// Load reads the stored value of key into out; false when there is none.
	Load func(ctx context.Context, key string, out any) (bool, error)
	// Save stores v under key.
	Save func(ctx context.Context, key string, v any) error
	// Now is the clock.
	Now func() time.Time
	// Logf logs what could not be read or saved.
	Logf func(format string, args ...any)
}

// Call is one call of a tool by an assistant conversation, as the book keeps it.
type Call struct {
	Tool string
	// Runtime is the calling conversation's: claude, codex, agy; "" when it is not known.
	Runtime string
	OK      bool
}

// Counts are one tool's calls, and how many of them failed.
type Counts struct {
	Calls  int `json:"calls"`
	Errors int `json:"errors,omitempty"`
}

// WorkerRuntime is the runtime the calls of Agents (not the main conversation's) are counted under: their use is
// counted, and nothing else of them is kept.
const WorkerRuntime = "agent"

type usageDoc struct {
	// Days holds the counts by day (UTC, "2006-01-02"), runtime ("" unknown) and tool.
	Days map[string]map[string]map[string]Counts `json:"days"`
}

// Book is the record of tool use. Record is cheap and never blocks on the store; Flush writes what changed.
type Book struct {
	h Host

	mu      sync.Mutex
	loaded  bool
	usage   usageDoc
	changes int64 // increases with every change; Flush compares it with what it wrote
	written int64

	core coreState // the adaptive core tools (core.go)
}

// New makes a book; Load reads what was stored before.
func New(h Host) *Book {
	return &Book{h: h, usage: usageDoc{Days: map[string]map[string]map[string]Counts{}}}
}

func (b *Book) now() time.Time {
	if b.h.Now != nil {
		return b.h.Now()
	}
	return time.Now()
}

func (b *Book) logf(format string, args ...any) {
	if b.h.Logf != nil {
		b.h.Logf(format, args...)
	}
}

// Load reads the stored usage and core tools once, adding what was recorded before it; later calls do
// nothing. A value that cannot be read is logged and left out.
func (b *Book) Load(ctx context.Context) {
	b.mu.Lock()
	done := b.loaded
	b.loaded = true
	b.mu.Unlock()
	if done || b.h.Load == nil {
		return
	}
	var usage usageDoc
	if _, err := b.h.Load(ctx, UsageKey, &usage); err != nil {
		b.logf("tool use: read usage: %v", err)
	}
	b.loadCore(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	for day, runtimes := range usage.Days {
		for runtime, tools := range runtimes {
			for tool, c := range tools {
				b.add(day, runtime, tool, c)
			}
		}
	}
	b.prune(b.now())
}

// Record keeps one call: its count, and whether it failed.
func (b *Book) Record(c Call) {
	if c.Tool == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	counts := Counts{Calls: 1}
	if !c.OK {
		counts.Errors = 1
	}
	b.add(b.now().UTC().Format(time.DateOnly), c.Runtime, c.Tool, counts)
	b.changes++
}

func (b *Book) add(day, runtime, tool string, c Counts) {
	runtimes := b.usage.Days[day]
	if runtimes == nil {
		runtimes = map[string]map[string]Counts{}
		b.usage.Days[day] = runtimes
	}
	tools := runtimes[runtime]
	if tools == nil {
		tools = map[string]Counts{}
		runtimes[runtime] = tools
	}
	old := tools[tool]
	tools[tool] = Counts{Calls: old.Calls + c.Calls, Errors: old.Errors + c.Errors}
}

// prune drops the usage older than Window.
func (b *Book) prune(now time.Time) {
	oldest := now.Add(-Window)
	for day := range b.usage.Days {
		if t, err := time.Parse(time.DateOnly, day); err != nil || t.Before(oldest.UTC().Truncate(24*time.Hour)) {
			delete(b.usage.Days, day)
		}
	}
}

// Flush stores the usage when something changed since the last Flush, pruned to Window. The store is
// written outside the book's lock: Record does not wait for it.
func (b *Book) Flush(ctx context.Context) error {
	if b.h.Save == nil {
		return nil
	}
	b.mu.Lock()
	if b.changes == b.written {
		b.mu.Unlock()
		return nil
	}
	b.prune(b.now())
	gen := b.changes
	usage := usageDoc{Days: make(map[string]map[string]map[string]Counts, len(b.usage.Days))}
	for day, runtimes := range b.usage.Days {
		r := make(map[string]map[string]Counts, len(runtimes))
		for runtime, tools := range runtimes {
			r[runtime] = cloneMap(tools)
		}
		usage.Days[day] = r
	}
	b.mu.Unlock()
	if err := b.h.Save(ctx, UsageKey, usage); err != nil {
		return err
	}
	b.mu.Lock()
	b.written = max(b.written, gen)
	b.mu.Unlock()
	return nil
}

func cloneMap(m map[string]Counts) map[string]Counts {
	out := make(map[string]Counts, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Usage is each tool's calls since since (whole days, UTC) on runtime; "" counts every runtime.
func (b *Book) Usage(runtime string, since time.Time) map[string]Counts {
	first := since.UTC().Format(time.DateOnly)
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]Counts{}
	for day, runtimes := range b.usage.Days {
		if day < first {
			continue
		}
		for r, tools := range runtimes {
			if runtime != "" && r != runtime {
				continue
			}
			for tool, c := range tools {
				old := out[tool]
				out[tool] = Counts{Calls: old.Calls + c.Calls, Errors: old.Errors + c.Errors}
			}
		}
	}
	return out
}
