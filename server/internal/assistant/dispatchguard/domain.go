// Package dispatchguard enforces opt-in per-conversation dispatch tool restrictions across both tool discovery and
// model-entry admission, failing closed when an enabled policy cannot be read or validated.
package dispatchguard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	SettingKey  = "assistant.dispatch_guard"
	RefusalText = "Dispatch is refused by the configured guard."
	MaxTargets  = 32
	MaxIDRunes  = 256
	MaxExpiry   = time.Hour
)

// ToolNames returns the dispatch tool names governed by the guard.
func ToolNames() []string {
	return append([]string(nil), assistantwire.DispatchGuardTools...)
}

// Target names one assistant conversation on one machine and the dispatch tools it may not call.
type Target struct {
	MachineID string   `json:"machine_id"`
	SessionID string   `json:"session_id"`
	Deny      []string `json:"deny"`
}

// Policy is the stored dispatch guard policy. ExpiresAt is required for an enabled policy written by an extension, and
// must be at most one hour ahead. A full credential may store one without an expiry.
type Policy struct {
	Enabled   bool       `json:"enabled"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Targets   []Target   `json:"targets"`
}

// Clone returns an isolated copy of Policy.
func (g Policy) Clone() Policy {
	out := g
	out.Targets = make([]Target, len(g.Targets))
	for i, target := range g.Targets {
		out.Targets[i] = target
		out.Targets[i].Deny = append([]string(nil), target.Deny...)
	}
	return out
}

func validID(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && len([]rune(s)) <= MaxIDRunes &&
		!strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// Validate checks a policy before storing or using it. allowNoExpiry distinguishes full credentials from extensions.
func (g Policy) Validate(allowNoExpiry bool, now time.Time) error {
	if g.Enabled && len(g.Targets) == 0 {
		return errors.New("an enabled dispatch guard needs at least one target")
	}
	if len(g.Targets) > MaxTargets {
		return fmt.Errorf("dispatch_guard.targets has %d entries; at most %d", len(g.Targets), MaxTargets)
	}
	seenTargets := map[string]bool{}
	for i, target := range g.Targets {
		if !validID(target.MachineID) || !validID(target.SessionID) {
			return fmt.Errorf("dispatch_guard.targets[%d] needs non-empty machine_id and session_id", i)
		}
		key := target.MachineID + "\x00" + target.SessionID
		if seenTargets[key] {
			return fmt.Errorf("dispatch_guard.targets[%d] repeats a target", i)
		}
		seenTargets[key] = true
		if len(target.Deny) == 0 {
			return fmt.Errorf("dispatch_guard.targets[%d].deny is empty", i)
		}
		seenTools := map[string]bool{}
		for _, name := range target.Deny {
			if !slices.Contains(assistantwire.DispatchGuardTools, name) || seenTools[name] {
				return fmt.Errorf("dispatch_guard.targets[%d].deny has an unsupported or repeated entry", i)
			}
			seenTools[name] = true
		}
	}
	if g.ExpiresAt != nil {
		if !g.ExpiresAt.After(now) {
			return errors.New("dispatch_guard.expires_at must be in the future")
		}
		if !allowNoExpiry && g.ExpiresAt.After(now.Add(MaxExpiry)) {
			return errors.New("dispatch_guard.expires_at must be at most one hour ahead")
		}
	} else if !allowNoExpiry && g.Enabled && len(g.Targets) > 0 {
		return errors.New("an enabled dispatch guard written by an extension needs expires_at")
	}
	return nil
}

// Store is the narrow persistence interface read by dispatchguard.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
}

// Dependencies configures a dispatchguard Domain.
type Dependencies struct {
	Store func() Store
	Clock func() time.Time
	Logf  func(string, ...any)
}

// Domain owns policy evaluation, its in-memory fallback for storeless tests, and its clock.
type Domain struct {
	store func() Store
	logf  func(string, ...any)

	mu    sync.Mutex
	clock func() time.Time
	set   bool
	value Policy
}

// New constructs a dispatchguard Domain.
func New(deps Dependencies) *Domain {
	store := deps.Store
	if store == nil {
		store = func() Store { return nil }
	}
	clock := deps.Clock
	if clock == nil {
		clock = time.Now
	}
	logf := deps.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Domain{store: store, clock: clock, logf: logf}
}

// SetClock swaps the domain's clock (used by deterministic expiry tests) and returns a restore function.
func (d *Domain) SetClock(fn func() time.Time) func() {
	if fn == nil {
		fn = time.Now
	}
	d.mu.Lock()
	prev := d.clock
	d.clock = fn
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		d.clock = prev
		d.mu.Unlock()
	}
}

func (d *Domain) now() time.Time {
	d.mu.Lock()
	fn := d.clock
	d.mu.Unlock()
	return fn().UTC()
}

// Load reads the active policy from the backing store, or the in-memory fallback when no store is attached.
func (d *Domain) Load(ctx context.Context) (Policy, bool, error) {
	if st := d.store(); st != nil {
		var g Policy
		ok, err := st.Setting(ctx, SettingKey, &g)
		return g, ok, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.value.Clone(), d.set, nil
}

func allTools() map[string]bool {
	out := make(map[string]bool, len(assistantwire.DispatchGuardTools))
	for _, name := range assistantwire.DispatchGuardTools {
		out[name] = true
	}
	return out
}

// Denied is the one decision shared by the visible tool list and call admission. A read or validation failure denies
// every dispatch tool; unrelated tools and non-target conversations with a valid policy are left alone.
func (d *Domain) Denied(ctx context.Context, machine, session string) map[string]bool {
	g, ok, err := d.Load(ctx)
	now := d.now()
	if err != nil {
		d.logf("assistant: dispatch guard unavailable; dispatch tools fail closed")
		return allTools()
	}
	if !ok || !g.Enabled || g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
		return nil
	}
	if err := g.Validate(true, now); err != nil {
		d.logf("assistant: invalid enabled dispatch guard; dispatch tools fail closed")
		return allTools()
	}
	denied := map[string]bool{}
	for _, target := range g.Targets {
		if target.MachineID != machine || target.SessionID != session {
			continue
		}
		for _, name := range target.Deny {
			denied[name] = true
		}
	}
	return denied
}

// Refusal is the model-entry admission check. It runs before the called tool parses its arguments and never includes
// the tool name, arguments, target or policy in its error.
func (d *Domain) Refusal(ctx context.Context, machine, session, tool string) error {
	if !slices.Contains(assistantwire.DispatchGuardTools, tool) {
		return nil
	}
	if d.Denied(ctx, machine, session)[tool] {
		return errors.New(i18n.T(i18n.En, "assistant-dispatch_guard.refused"))
	}
	return nil
}

// Capture keeps one effective decision shared by filtering and the revision returned for that list. A later admission
// check uses a new capture, while the response always uses the capture sampled by FilterTools.
type Capture struct {
	denied  map[string]bool
	sampled bool
	// Disabled are the tools the owner's tool policy keeps from the list, sent beside it.
	Disabled []string
}

type captureKey struct{}

// WithCapture binds a fresh Capture to ctx and returns both.
func WithCapture(ctx context.Context) (context.Context, *Capture) {
	c := &Capture{}
	return context.WithValue(ctx, captureKey{}, c), c
}

// CaptureFrom extracts the active Capture from ctx, if any.
func CaptureFrom(ctx context.Context) *Capture {
	c, _ := ctx.Value(captureKey{}).(*Capture)
	return c
}

// DeniedForDiscovery samples Denied once into ctx's Capture so tool filtering and revision computation observe the
// same decision even if the store changes or expires in between.
func (d *Domain) DeniedForDiscovery(ctx context.Context, machine, session string) map[string]bool {
	if capture := CaptureFrom(ctx); capture != nil {
		if !capture.sampled {
			capture.denied = d.Denied(ctx, machine, session)
			capture.sampled = true
		}
		return capture.denied
	}
	return d.Denied(ctx, machine, session)
}

// FilterTools narrows an actual tool list with the same decision as Refusal. Empty targets are unchanged.
func (d *Domain) FilterTools(ctx context.Context, machine, session string, tools []proto.Tool) []proto.Tool {
	if machine == "" && session == "" {
		return tools
	}
	denied := d.DeniedForDiscovery(ctx, machine, session)
	if len(denied) == 0 {
		return tools
	}
	out := make([]proto.Tool, 0, len(tools))
	for _, tool := range tools {
		if !denied[tool.Name] {
			out = append(out, tool)
		}
	}
	return out
}

// DiscoveryCursor includes the effective per-target filter state, not only explicit policy writes. Natural expiry and a
// read failure changing into recovery therefore invalidate a previous revision-aware tool list.
func (d *Domain) DiscoveryCursor(ctx context.Context, machine, session string, assistant bool, base string) string {
	if !assistant {
		return base
	}
	denied := d.DeniedForDiscovery(ctx, machine, session)
	if len(denied) == 0 {
		return base
	}
	names := make([]string, 0, len(denied))
	for name := range denied {
		names = append(names, name)
	}
	slices.Sort(names)
	return base + ":guard=" + strings.Join(names, ",")
}
