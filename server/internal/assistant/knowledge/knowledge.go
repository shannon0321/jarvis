// Package knowledge is the manager's knowledge store: its status and owner-only configuration (settings.go), the
// owner's standing rules as Settings shows and changes them (rules.go), the proof that a rule is the owner's
// (source.go) and the rules a hand-out carries (handout.go).
package knowledge

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/knowledgemcp"
)

var errUnavailable = errors.New("engineering knowledge is unavailable")

// ReadRecord is one knowledge_read row paired with the session's stored knowledge_told JSON (if any).
type ReadRecord struct {
	MachineID string
	SessionID string
	Page      string
	ReadAt    time.Time
	Told      []byte
}

// Memory is what the manager keeps for the knowledge store over restarts: which sessions opened which pages, what each
// was told of the owner's rules, and what the owner typed to the main conversation lately.
type Memory interface {
	PutKnowledgeRead(ctx context.Context, machine, session, page string, at time.Time) error
	KnowledgeReadsWithToldSince(ctx context.Context, since time.Time) ([]ReadRecord, error)
	KnowledgeReadsBySession(ctx context.Context, machine, session string) ([]string, error)
	KnowledgeTold(ctx context.Context, session string) ([]byte, error)
	PutKnowledgeTold(ctx context.Context, session string, told []byte, at time.Time) error
	PutOwnerWords(ctx context.Context, words string, at time.Time) error
	OwnerWordsSince(ctx context.Context, since time.Time) ([]string, error)
}

// Dependencies of the knowledge store's settings; Store is injected by tests. Without Records no session writes rules.
type Dependencies struct {
	Store   *engine.Engine
	HTTP    bool
	Records Records
	Lines   Lines
	Memory  Memory
	Lang    func(context.Context) i18n.Lang
	Now     func() time.Time
	Logf    func(string, ...any)
}

// Domain is the manager's knowledge store: its status and its owner-only configuration (settings.go).
type Domain struct {
	store       *engine.Engine
	httpEnabled bool
	records     Records
	lines       Lines
	memory      Memory
	lang        func(context.Context) i18n.Lang
	now         func() time.Time
	logf        func(string, ...any)

	mu    sync.Mutex
	heard map[string]*heard            // what each conversation and Agent was told of the rules, as sessions keeps it
	lost  map[string]int               // how often each one's context was lost since the manager started
	shown map[string]map[string]string // the rules listed to each main conversation in its context: page → sentence
	debt  map[string]*sessionDebt      // per-session knowledge debt for one-line completion nudges
}

func New(d Dependencies) *Domain {
	if d.Store == nil {
		d.Store = engine.New(engine.Options{StateDir: filepath.Join(identity.HomeDir(), "knowledge")})
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Lang == nil {
		d.Lang = func(context.Context) i18n.Lang { return i18n.Default }
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	return &Domain{store: d.Store, httpEnabled: d.HTTP, records: d.Records, lines: d.Lines, memory: d.Memory, lang: d.Lang, now: d.Now, logf: d.Logf,
		heard: map[string]*heard{}, lost: map[string]int{}, shown: map[string]map[string]string{}, debt: map[string]*sessionDebt{}}
}

func (d *Domain) HTTPEnabled() bool { return d != nil && d.httpEnabled }

func (d *Domain) Mounted() bool { return d != nil && d.store.Mounted() }

func (d *Domain) Session(identity string) *knowledgemcp.Server {
	return knowledgemcp.New(d.store, "session", identity)
}

// Owner are the knowledge tools of the main conversation, which writes the owner's rules.
func (d *Domain) Owner(identity string) *knowledgemcp.Server {
	s := d.Session(identity)
	if d.records != nil {
		s.Owned(proof{d})
	}
	return s
}

// OwnerTyped keeps what the owner typed to the main conversation from the app, which a rule's quote is looked for in.
func (d *Domain) OwnerTyped(ctx context.Context, words string) {
	if d == nil || d.memory == nil || strings.TrimSpace(words) == "" {
		return
	}
	if err := d.memory.PutOwnerWords(ctx, words, d.now()); err != nil {
		d.logf("knowledge: keep what the owner typed: %v", err)
	}
}
