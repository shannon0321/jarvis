package assistant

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

// A dispatch guard limits only the conversations its targets name. It is off by default: no stored policy, an
// explicitly disabled one and an expired one leave both the tool list and every start path as they were. An enabled
// policy that cannot be read or validated fails closed for dispatch tools, with one fixed refusal that carries none
// of the policy, target, tool input or underlying error.
const (
	dispatchGuardSetting     = "assistant.dispatch_guard"
	dispatchGuardRefusalText = "Dispatch is refused by the configured guard."
	dispatchGuardMaxTargets  = 32
	dispatchGuardMaxIDRunes  = 256
	dispatchGuardMaxExpiry   = time.Hour
)

var dispatchGuardToolNames = append([]string(nil), assistantwire.DispatchGuardTools...)
var dispatchGuardNow = time.Now

// DispatchGuardTarget names one assistant conversation on one machine and the dispatch tools it may not call.
type DispatchGuardTarget struct {
	MachineID string   `json:"machine_id"`
	SessionID string   `json:"session_id"`
	Deny      []string `json:"deny"`
}

// DispatchGuard is the stored policy. ExpiresAt is required for an enabled policy written by an extension, and must
// be at most one hour ahead. A full credential may store one without an expiry.
type DispatchGuard struct {
	Enabled   bool                  `json:"enabled"`
	ExpiresAt *time.Time            `json:"expires_at,omitempty"`
	Targets   []DispatchGuardTarget `json:"targets"`
}

type dispatchGuardBook struct {
	mu    sync.Mutex
	set   bool
	value DispatchGuard
}

func (g DispatchGuard) clone() DispatchGuard {
	out := g
	out.Targets = make([]DispatchGuardTarget, len(g.Targets))
	for i, target := range g.Targets {
		out.Targets[i] = target
		out.Targets[i].Deny = append([]string(nil), target.Deny...)
	}
	return out
}

func validGuardID(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && len([]rune(s)) <= dispatchGuardMaxIDRunes &&
		!strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// validate checks a policy before storing or using it. allowNoExpiry distinguishes full credentials from extensions.
func (g DispatchGuard) validate(allowNoExpiry bool, now time.Time) error {
	if g.Enabled && len(g.Targets) == 0 {
		return errors.New("an enabled dispatch guard needs at least one target")
	}
	if len(g.Targets) > dispatchGuardMaxTargets {
		return fmt.Errorf("dispatch_guard.targets has %d entries; at most %d", len(g.Targets), dispatchGuardMaxTargets)
	}
	seenTargets := map[string]bool{}
	for i, target := range g.Targets {
		if !validGuardID(target.MachineID) || !validGuardID(target.SessionID) {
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
			if !slices.Contains(dispatchGuardToolNames, name) || seenTools[name] {
				return fmt.Errorf("dispatch_guard.targets[%d].deny has an unsupported or repeated entry", i)
			}
			seenTools[name] = true
		}
	}
	if g.ExpiresAt != nil {
		if !g.ExpiresAt.After(now) {
			return errors.New("dispatch_guard.expires_at must be in the future")
		}
		if !allowNoExpiry && g.ExpiresAt.After(now.Add(dispatchGuardMaxExpiry)) {
			return errors.New("dispatch_guard.expires_at must be at most one hour ahead")
		}
	} else if !allowNoExpiry && g.Enabled && len(g.Targets) > 0 {
		return errors.New("an enabled dispatch guard written by an extension needs expires_at")
	}
	return nil
}

func (s *Service) loadDispatchGuard(ctx context.Context) (DispatchGuard, bool, error) {
	if st := s.store(); st != nil {
		var g DispatchGuard
		ok, err := st.Setting(ctx, dispatchGuardSetting, &g)
		return g, ok, err
	}
	book := &s.guard
	book.mu.Lock()
	defer book.mu.Unlock()
	return book.value.clone(), book.set, nil
}

func allDispatchGuardTools() map[string]bool {
	out := make(map[string]bool, len(dispatchGuardToolNames))
	for _, name := range dispatchGuardToolNames {
		out[name] = true
	}
	return out
}

// guardDenied is the one decision shared by the visible tool list and call admission. A read or validation failure
// denies every dispatch tool; unrelated tools and non-target conversations with a valid policy are left alone.
func (s *Service) guardDenied(ctx context.Context, machine, session string) map[string]bool {
	g, ok, err := s.loadDispatchGuard(ctx)
	now := dispatchGuardNow().UTC()
	if err != nil {
		s.logf("assistant: dispatch guard unavailable; dispatch tools fail closed")
		return allDispatchGuardTools()
	}
	if !ok || !g.Enabled || g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
		return nil
	}
	if err := g.validate(true, now); err != nil {
		s.logf("assistant: invalid enabled dispatch guard; dispatch tools fail closed")
		return allDispatchGuardTools()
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

// guardRefusal is the model-entry admission check. It runs before the called tool parses its arguments and never
// includes the tool name, arguments, target or policy in its error.
func (s *Service) guardRefusal(ctx context.Context, machine, session, tool string) error {
	if !slices.Contains(dispatchGuardToolNames, tool) {
		return nil
	}
	if s.guardDenied(ctx, machine, session)[tool] {
		return errors.New(i18n.T(i18n.En, "assistant-dispatch_guard.refused"))
	}
	return nil
}

// guardTools narrows an actual tool list with the same decision as guardRefusal. Empty targets are unchanged.
func (s *Service) guardTools(ctx context.Context, machine, session string, tools []proto.Tool) []proto.Tool {
	if machine == "" && session == "" {
		return tools
	}
	denied := s.guardDeniedForDiscovery(ctx, machine, session)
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

// ToolsFor is the assistant's own tool list for one conversation.
func (s *Service) ToolsFor(ctx context.Context, machine, session string) []proto.Tool {
	return s.guardTools(ctx, machine, session, s.Tools(ctx))
}

// guardDecisionCapture keeps one effective decision shared by filtering and the revision returned for that list.
// A later admission check uses a new capture, while the response always uses the capture sampled by guardTools.
type guardDecisionCapture struct {
	denied  map[string]bool
	sampled bool
	// disabled are the tools the owner's tool policy keeps from the list, sent beside it.
	disabled []string
}

type guardDecisionKey struct{}

func (s *Service) guardDeniedForDiscovery(ctx context.Context, machine, session string) map[string]bool {
	if capture, ok := ctx.Value(guardDecisionKey{}).(*guardDecisionCapture); ok {
		if !capture.sampled {
			capture.denied = s.guardDenied(ctx, machine, session)
			capture.sampled = true
		}
		return capture.denied
	}
	return s.guardDenied(ctx, machine, session)
}

// guardDiscoveryCursor includes the effective per-target filter state, not only explicit policy writes. Natural
// expiry and a read failure changing into recovery therefore invalidate a previous revision-aware tool list.
func (s *Service) guardDiscoveryCursor(ctx context.Context, machine, session string, assistant bool, base string) string {
	if !assistant {
		return base
	}
	denied := s.guardDeniedForDiscovery(ctx, machine, session)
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
