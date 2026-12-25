// Package events delivers Todo changes and decisions to subscribed extensions.
package events

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

const (
	settle        = time.Second
	eventLimit    = 512
	firstRetry    = 30 * time.Second
	maxRetry      = 10 * time.Minute
	noticeTimeout = 10 * time.Second
)

func retryDelay(tries int) time.Duration {
	d := firstRetry
	for range min(tries, 8) {
		d *= 2
	}
	return min(d, maxRetry)
}

// Mark is the comparable state observed by change notifications.
type Mark struct {
	Title          string
	Done           bool
	Failed         bool
	Bound          bool
	Thread         assistantwire.TodoEventThread
	Supervisor     string
	Kind           string
	HasResponsible bool
	Responsible    assistantwire.TodoEventResponsible
}

func (m Mark) eventThread() *assistantwire.TodoEventThread {
	if !m.Bound {
		return nil
	}
	return &m.Thread
}

func (m Mark) eventResponsible() *assistantwire.TodoEventResponsible {
	if !m.HasResponsible {
		return nil
	}
	return &m.Responsible
}

func (m Mark) change(id, what string) assistantwire.TodoChangedEvent {
	return assistantwire.TodoChangedEvent{ID: id, Title: m.Title, Thread: m.eventThread(), Done: m.Done,
		Supervisor: m.Supervisor, Kind: m.Kind, Responsible: m.eventResponsible(), What: what}
}

// Evidence retains the parts of a deleted Todo that its visibility depends on.
type Evidence struct {
	Conversations []string
	Links         []Link
	Open          bool
}

type Link struct {
	MachineID string
	SessionID string
	Cwd       string
	Active    bool
}

type Verdict uint8

const (
	Shown  Verdict = iota
	Untold         // Visibility is unknown. Retry before disclosing any history.
	Hidden         // The record is private or no longer kept.
)

type Source interface {
	Snapshot() map[string]Mark
	Mark(id string) (Mark, bool)
}

type Publisher interface {
	PublishChanged(assistantwire.TodoChangedEvent) error
	PublishDecision(assistantwire.TodoDecisionEvent) error
}

type Dependencies struct {
	Source    Source
	Publisher Publisher
	Verdicts  func(context.Context, []string, map[string]*Evidence) map[string]Verdict
	Context   func() context.Context
	After     func(time.Duration, func())
	Log       func(string, ...any)
}

type Domain struct {
	source    Source
	publisher Publisher
	verdicts  func(context.Context, []string, map[string]*Evidence) map[string]Verdict
	context   func() context.Context
	after     func(time.Duration, func())
	log       func(string, ...any)

	mu         sync.Mutex
	marks      map[string]Mark
	gone       map[string]*Evidence
	armed      bool
	flushing   sync.Mutex
	retryArmed bool
	retries    int

	qmu       sync.Mutex
	pending   []notice
	running   bool
	dropped   bool
	held      []notice
	heldArmed bool
	heldTries int
}

func New(d Dependencies) *Domain {
	return &Domain{source: d.Source, publisher: d.Publisher, verdicts: d.Verdicts, context: d.Context, after: d.After, log: d.Log}
}

func (d *Domain) Enabled() bool { return d.publisher != nil }

// Baseline remembers the initial Todo state without publishing changes for it.
func (d *Domain) Baseline(marks map[string]Mark) {
	d.mu.Lock()
	d.marks = marks
	d.mu.Unlock()
}

// Remove keeps the Todo's final evidence for the deletion notification.
func (d *Domain) Remove(id string, evidence *Evidence) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.marks != nil {
		if d.gone == nil {
			d.gone = make(map[string]*Evidence)
		}
		d.gone[id] = evidence
	}
}
