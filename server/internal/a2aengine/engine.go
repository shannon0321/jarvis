// Package a2aengine is the one engine every A2A exchange of Persona goes through, between the owner's own sessions
// and out to other agents alike. An exchange is an Envelope: who sends, to whom, the A2A v1.0 message, the binding
// that carries it and the trust zone of its receiver. The engine refuses at the outbound red line (internal/dlp)
// every part bound for a paired or external agent that holds a credential or a private path, hands the rest to the
// binding, and audits each exchange, delivered or not. The bindings plug in: the internal runtime (the node's own
// delivery), standard A2A v1.0 over HTTPS, the reverse pull-lease and Persona's original push.
package a2aengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/dlp"
)

// The rules the outbound red line refuses an envelope by.
const (
	RuleCredential = "dlp.credential"
	RulePath       = "dlp.path"
)

// Envelope is one exchange.
type Envelope struct {
	ID        string
	From      string
	To        string
	Binding   a2awire.Binding
	TrustZone a2awire.TrustZone
	Message   a2awire.Message
	SkillHint string
	At        time.Time
}

// Outcome is what a binding did with an envelope: a word of its own (delivered, accepted, queued, …), the task it
// made or moved, and a short detail.
type Outcome struct {
	State  string
	TaskID string
	Detail string
}

// Binding carries envelopes of one kind.
type Binding interface {
	Name() a2awire.Binding
	Deliver(ctx context.Context, env Envelope) (Outcome, error)
}

// BindingFunc is a binding made of a function.
type BindingFunc struct {
	Kind a2awire.Binding
	Fn   func(ctx context.Context, env Envelope) (Outcome, error)
}

// Name is the binding's name.
func (b BindingFunc) Name() a2awire.Binding { return b.Kind }

// Deliver runs the function.
func (b BindingFunc) Deliver(ctx context.Context, env Envelope) (Outcome, error) {
	return b.Fn(ctx, env)
}

// AuditRecord is one exchange as the audit keeps it: never its content, only its shape and fate.
type AuditRecord struct {
	At         time.Time
	EnvelopeID string
	Binding    string
	TrustZone  string
	From       string
	To         string
	MessageID  string
	TaskID     string
	Parts      int
	Bytes      int
	Verdict    string // a red-line rule, or ""
	Outcome    string
	Error      string
}

// Auditor keeps the audit.
type Auditor interface {
	Audit(ctx context.Context, r AuditRecord) error
}

// Clock is the engine's time.
type Clock interface{ Now() time.Time }

// Dependencies are the engine's collaborators.
type Dependencies struct {
	Bindings []Binding
	Audit    Auditor
	Clock    Clock
	Logf     func(string, ...any)
}

// Engine dispatches envelopes.
type Engine struct {
	mu       sync.RWMutex
	bindings map[a2awire.Binding]Binding
	audit    Auditor
	clock    Clock
	logf     func(string, ...any)
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// New makes an engine.
func New(deps Dependencies) *Engine {
	e := &Engine{bindings: map[a2awire.Binding]Binding{}, audit: deps.Audit, clock: deps.Clock, logf: deps.Logf}
	if e.clock == nil {
		e.clock = wallClock{}
	}
	if e.logf == nil {
		e.logf = func(string, ...any) {}
	}
	for _, b := range deps.Bindings {
		e.bindings[b.Name()] = b
	}
	return e
}

// Register adds or replaces a binding.
func (e *Engine) Register(b Binding) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.bindings[b.Name()] = b
}

// ErrNoBinding: the envelope names a binding the engine does not have.
var ErrNoBinding = errors.New("a2a: no such binding")

// BlockedError is an envelope the outbound red line refused; nothing left.
type BlockedError struct{ Rule string }

func (e *BlockedError) Error() string {
	if e.Rule == RulePath {
		return "the message names a private local path; it was not sent"
	}
	return "the message contains what looks like a credential or a key; it was not sent"
}

// Dispatch carries env by its binding.
func (e *Engine) Dispatch(ctx context.Context, env Envelope) (Outcome, error) {
	e.mu.RLock()
	b, ok := e.bindings[env.Binding]
	e.mu.RUnlock()
	if !ok {
		return Outcome{}, fmt.Errorf("%w %q", ErrNoBinding, env.Binding)
	}
	return e.DispatchWith(ctx, b, env)
}

// DispatchWith carries env by b, a binding that lives with its caller (the internal runtime's delivery).
func (e *Engine) DispatchWith(ctx context.Context, b Binding, env Envelope) (Outcome, error) {
	if env.At.IsZero() {
		env.At = e.clock.Now().UTC()
	}
	if env.Binding == "" {
		env.Binding = b.Name()
	}
	rec := AuditRecord{At: env.At, EnvelopeID: env.ID, Binding: string(env.Binding), TrustZone: string(env.TrustZone),
		From: env.From, To: env.To, MessageID: env.Message.MessageID, TaskID: env.Message.TaskID,
		Parts: len(env.Message.Parts), Bytes: Size(env.Message)}
	if env.TrustZone.Outbound() || env.TrustZone == "" {
		if rule := Guard(env.Message); rule != "" {
			rec.Verdict, rec.Outcome = rule, "blocked"
			e.record(ctx, rec)
			return Outcome{State: "blocked", Detail: rule}, &BlockedError{Rule: rule}
		}
	}
	out, err := b.Deliver(ctx, env)
	rec.Outcome = out.State
	if out.TaskID != "" {
		rec.TaskID = out.TaskID
	}
	if err != nil {
		rec.Error = clip(err.Error(), 300)
		if rec.Outcome == "" {
			rec.Outcome = "failed"
		}
	}
	e.record(ctx, rec)
	return out, err
}

func (e *Engine) record(ctx context.Context, r AuditRecord) {
	if e.audit == nil {
		return
	}
	if err := e.audit.Audit(context.WithoutCancel(ctx), r); err != nil {
		e.logf("a2a: audit %s: %v", r.EnvelopeID, err)
	}
}

// Guard is the outbound red line over a message: every part, its text, URL, file name, data and raw bytes, and the
// message's metadata. It answers the rule that refuses it, or "".
func Guard(m a2awire.Message) string {
	if rule := ScanParts(m.Parts); rule != "" {
		return rule
	}
	return scan(dataText(m.Metadata))
}

// ScanParts is the red line over parts (an artifact's, a message's).
func ScanParts(parts []a2awire.Part) string {
	for _, p := range parts {
		for _, s := range partTexts(p) {
			if rule := scan(s); rule != "" {
				return rule
			}
		}
	}
	return ""
}

func partTexts(p a2awire.Part) []string {
	out := []string{p.Filename, dataText(p.Metadata)}
	switch {
	case p.Text != nil:
		out = append(out, *p.Text)
	case p.URL != nil:
		out = append(out, *p.URL)
	case len(p.Data) > 0:
		out = append(out, dataText(p.Data))
	case p.Raw != nil:
		out = append(out, string(p.Raw))
	}
	return out
}

// dataText is structured data as the red line reads it: its JSON with every string unescaped, so a key split by an
// escape is still found.
func dataText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			b.WriteString(x)
			b.WriteByte('\n')
		case []any:
			for _, item := range x {
				walk(item)
			}
		case map[string]any:
			for k, item := range x {
				b.WriteString(k)
				b.WriteString(": ")
				walk(item)
			}
		}
	}
	walk(v)
	return b.String() + string(raw)
}

func scan(s string) string {
	switch dlp.Scan(s) {
	case dlp.Credential:
		return RuleCredential
	case dlp.Path:
		return RulePath
	}
	return ""
}

// Size is a message's content in bytes.
func Size(m a2awire.Message) int {
	n := len(m.Metadata)
	for _, p := range m.Parts {
		n += len(p.Raw) + len(p.Data) + len(p.Filename) + len(p.Metadata)
		if p.Text != nil {
			n += len(*p.Text)
		}
		if p.URL != nil {
			n += len(*p.URL)
		}
	}
	return n
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
