// Package wiring is Settings › Wiring: what the owner's Agents have wired up, read from what the manager already holds,
// and two brakes (pausing, and a dry run that only matches). The wiring snapshot uses only manager state.
// The Android status route reads live observations from enabled computers.
package wiring

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Clock is the time a read is made at.
type Clock interface{ Now() time.Time }

// Catalog compiles what a new conversation of a kind lists now, as its sessions would.
type Catalog interface {
	Kind(ctx context.Context, kind string) (KindCatalog, error)
}

// SourceOperations is the settings port the manager's catalog adapter also provides.
type SourceOperations interface {
	ReloadMCPSource(context.Context, string) (assistantwire.MCPSourceReloadResult, error)
	PreviewMCPImport(context.Context, json.RawMessage) (json.RawMessage, error)
	PreviewLegoBundle(context.Context, json.RawMessage) (assistantwire.ValidationReport, json.RawMessage, error)
}

type androidStatusReader interface {
	AndroidStatuses(context.Context, string) ([]string, map[string]proto.AndroidStatus, error)
}

// KindCatalog is one kind's tools and where they come from.
type KindCatalog struct {
	Role, Launcher string
	Tools          []Tool   // every listed tool, and every one the owner's policy turned off
	Sources        []Source // where tools come from beside Persona's own, whether or not they give this kind one
	EagerBytes     int      // up front, persona_call included, as Antigravity weighs it
	Overflow       []string // up front, but kept behind persona_call by Antigravity
	BudgetApplies  bool     // the launcher is Antigravity's, so the overflow is what happens now
	PolicyRevision int64
	ConfigError    string
}

// PersonaSource is the source of Persona's own tools.
const PersonaSource = "persona"

// Tool is one tool of a kind.
type Tool struct {
	Name, Source                      string
	Eager, Off, Asks, Floor, Override bool
	Bytes                             int // as Antigravity weighs it
}

// Source is where some tools come from, as the manager holds it.
type Source struct {
	ID, Name, Transport, RunOn, Origin string
	Health, Coverage                   string
	LastObservedAt                     *time.Time
	Disabled                           bool
}

// Rules are the hook rules the manager can read: the extensions' and its own files'.
type Rules interface {
	Rules(ctx context.Context) ([]Rule, error)
}

// Where a rule is declared.
const (
	FromExtension = "extension"
	FromFile      = "file"
	FromStore     = "store"
)

// Rule is one declared hook rule.
type Rule struct {
	Config                 hookwire.RuleConfig
	From                   string // FromExtension, FromFile or FromStore
	Origin                 string // a safe logical name: "extension:demo", "hooks/demo.json", "store"
	Title, Summary, Author string
	Disabled               bool
	Tripped                string // why the manager's breaker paused it, when the store does not keep that
}

// Inbox is the Inbox's consumers and the ways into it.
type Inbox interface {
	Flow(ctx context.Context) (assistantwire.InboxFlowSnapshot, error)
	Facts(ctx context.Context, since time.Time) (wiringstore.InboxFacts, error)
	Runs(ctx context.Context, ruleID string, limit int) ([]assistantwire.InboxDeliverySummary, error)
	Channels(ctx context.Context) ([]Channel, error)
}

// The classes of a Channel.
const (
	ChatPlugins = "chat_plugins"
	Connectors  = "connectors"
	HTTPPush    = "http_push"
)

// Channel is one way in: a chat plugin, a connector the Inbox pulls from, or a source that pushes.
type Channel struct {
	Class, ID, Title  string
	State             string // enabled | disabled | unauthenticated | read_error | unobserved
	Source            string // the id an inbox rule's sources name
	Coverage          string
	DirectMain        bool
	TrustSelfReported bool
	Received          int
	LastObservedAt    *time.Time
	LastEventAt       *time.Time
	Toggle            *assistantwire.WiringToggle
}

// Fleet is the owner's computers.
type Fleet interface {
	Computers(ctx context.Context) []Computer
}

// Computer is one of them; LastSeen only while it is away.
type Computer struct {
	ID, Name string
	Online   bool
	LastSeen time.Time
}

// Store keeps the definitions and their pauses (wiringstore.Store).
type Store interface {
	ExtensionBricks(ctx context.Context, kind string) ([]managerstore.ExtensionBrick, error)
	ExtensionBrick(ctx context.Context, kind, id string) (managerstore.ExtensionBrick, bool, error)
	SetExtensionBrickPaused(ctx context.Context, kind, id string, paused bool, by, reason string) (managerstore.ExtensionBrick, error)
}

// Dependencies are what the domain needs of the manager.
type Dependencies struct {
	Clock   Clock
	Catalog Catalog
	Rules   Rules
	Inbox   Inbox
	Fleet   Fleet
	Store   func() Store // nil without a database
	// CardLive: the owner's card of a definition's candidate (kind is the brick's) can still be answered.
	CardLive func(kind, card string) bool
	Trace    *Trace
	// Changed tells running conversations their tool lists changed; HooksChanged, that the stored rules did.
	Changed, HooksChanged func()
	InboxRetry            bool // the Inbox's retry route answers
	Logf                  func(string, ...any)
}

// Domain answers Settings › Wiring. It keeps no state of its own; the Trace is the manager's.
type Domain struct {
	deps Dependencies
	ops  SourceOperations
}

// New makes the domain.
func New(deps Dependencies) *Domain {
	if deps.Store == nil {
		deps.Store = func() Store { return nil }
	}
	if deps.CardLive == nil {
		deps.CardLive = func(string, string) bool { return false }
	}
	if deps.Logf == nil {
		deps.Logf = func(string, ...any) {}
	}
	ops, _ := deps.Catalog.(SourceOperations)
	return &Domain{deps: deps, ops: ops}
}

// What a request cannot do.
var (
	ErrInvalid     = errors.New("invalid wiring request")
	ErrNotFound    = errors.New("no such wiring row")
	ErrNotPausable = errors.New("nothing here can hold that back")
	ErrUnavailable = errors.New("wiring could not be read or written")
)

// The row ids are opaque and path-safe: a prefix for the kind of row and the domain's own id.
func rowID(prefix, id string) string {
	return prefix + "_" + base64.RawURLEncoding.EncodeToString([]byte(id))
}

func rowOf(id string) (prefix, own string, ok bool) {
	prefix, enc, found := strings.Cut(id, "_")
	if !found || len(prefix) != 1 {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || len(raw) == 0 {
		return "", "", false
	}
	return prefix, string(raw), true
}

const (
	sourceRow  = "s"
	hookRow    = "h"
	flowRow    = "f"
	channelRow = "c"
	roleRow    = "r"
	nodeRow    = "n"
)
