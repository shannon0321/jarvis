package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/selfsettings"
)

// The extensions' agent filters (#2428): the ones that hold go to every node with
// node.configure agent_filters, in the hub's part of a new connection (devices.connected, machineConnected) and again
// whenever they change (an extension turned on
// or off, its settings saved, installed, upgraded, removed); the node leaves matching sessions out of its list.

// agentFilters are the filters that hold now: the user's own (agents.blocked_sources, blockedSourcesSetting)
// and, of the extensions that are on, each filter whose when field is true. Never nil: an empty list tells the node to
// drop what it had.
func (h *Manager) agentFilters() []proto.AgentFilter {
	out := h.ownAgentFilters(context.Background())
	if h.extensions == nil || h.extensions.reg == nil {
		return out
	}
	h.extensions.declared(func(p *extension.Extension) {
		config := h.extensions.reg.Config(p)
		for _, f := range p.Manifest.AgentFilters() {
			if f.Holds(config) {
				out = append(out, proto.AgentFilter{Extension: p.Record.ID, ID: f.ID, Agents: f.Agents, Originators: f.Originators,
					AddedDirs: f.AddedDirs, FirstMessagePrefixes: f.FirstMessagePrefixes, Sources: f.Sources})
			}
		}
	})
	slices.SortFunc(out, func(a, b proto.AgentFilter) int {
		if a.Extension != b.Extension {
			if a.Extension < b.Extension {
				return -1
			}
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return out
}

// agentFilterHolds says whether p's filter id takes effect under its settings (the contributions list's switch).
func (ps *extensions) agentFilterHolds(p *extension.Extension, id string) bool {
	for _, f := range p.Full.AgentFilters() {
		if f.ID == id {
			return f.Holds(ps.reg.Config(p))
		}
	}
	return false
}

// agentFiltersChanged hands the filters to every online node when they differ from what was sent last, and takes each
// node's session list again so the apps see the change at once. A node that is offline gets them when it connects.
func (h *Manager) agentFiltersChanged(ctx context.Context) {
	filters := h.agentFilters()
	// Without extensions (none set up, or not loaded yet) only the user's own change, and each change goes out.
	if ps := h.extensions; ps != nil {
		b, _ := json.Marshal(filters)
		ps.mu.Lock()
		same := ps.filtersSent != nil && string(ps.filtersSent) == string(b)
		ps.filtersSent = b
		ps.mu.Unlock()
		if same {
			return
		}
	}
	for _, m := range h.machinesNow() {
		if !m.isOnline() {
			continue
		}
		go func(m *Machine) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if err := m.call(ctx, "node.configure", map[string]any{"agent_filters": filters}, nil); err != nil {
				h.logf("[%s] configure agent filters: %v", m.cfg.ID, err)
				return
			}
			// The node lists them again with the filters: the manager takes the list (it is its own) and the apps
			// get it from it.
			_ = m.call(ctx, "sessions.list", map[string]any{}, nil)
		}(m)
	}
}

// persona_settings agents.blocked_sources: the sources whose threads the user keeps out of Agents on every computer,
// such as the client an automation drives Codex with ({"custom": "<name>"}: custom:<name>). They are the
// user's own agent filter, handed to the nodes with the extensions' (agentFilters), so no extension is needed for
// it.

const blockedSourcesKey = "agents.blocked_sources"

// ownAgentFilterID names the user's own filter among the extensions' (whose Extension it leaves empty).
const ownAgentFilterID = "blocked_sources"

func (h *Manager) blockedSourcesSetting() selfsettings.Setting {
	return selfsettings.Setting{Key: blockedSourcesKey, Title: i18n.T(h.userLang(), "hub-self_settings_sourcesblocked.title"),
		About: "sources whose threads are kept out of Agents and its history on every computer, for the clients other " +
			"programs drive Codex with: a thread's source is its rollout's or database row's (cli, vscode, " +
			"exec, mcp, subagent, or custom:<name> for {\"custom\": name}). Kept sessions stay. get lists the patterns",
		Value: `add: a source or a path.Match glob of sources narrower than *, e.g. "custom:sidecar-*"; remove: the pattern`,
		Get: func(ctx context.Context) (string, error) {
			patterns, err := h.blockedSources(ctx)
			return selfsettings.OrNone(strings.Join(patterns, ", ")), err
		},
		Add: h.addBlockedSource, Remove: h.removeBlockedSource}
}

// blockedSources are the patterns kept.
func (h *Manager) blockedSources(ctx context.Context) ([]string, error) {
	var out []string
	if h.store != nil {
		if _, err := h.store.Setting(ctx, blockedSourcesKey, &out); err != nil {
			return nil, fmt.Errorf("read blocked sources: %w", err)
		}
	}
	return slices.DeleteFunc(out, func(p string) bool { return !proto.ValidSourcePattern(p) }), nil
}

// ownAgentFilters is the user's own filter of agent sessions: none without patterns, and none when they cannot be read
// (the extensions' still go).
func (h *Manager) ownAgentFilters(ctx context.Context) []proto.AgentFilter {
	patterns, err := h.blockedSources(ctx)
	if err != nil {
		h.logf("agent filters: %v", err)
	}
	if len(patterns) == 0 {
		return []proto.AgentFilter{}
	}
	return []proto.AgentFilter{{ID: ownAgentFilterID, Sources: patterns}}
}

func (h *Manager) addBlockedSource(ctx context.Context, v json.RawMessage) (*selfsettings.Change, error) {
	var p string
	if err := json.Unmarshal(v, &p); err != nil {
		return nil, errors.New("value must be a string: a source pattern")
	}
	if p = strings.TrimSpace(p); !proto.ValidSourcePattern(p) {
		return nil, fmt.Errorf("bad pattern %q: a source or a path.Match glob of sources narrower than *", p)
	}
	now, err := h.blockedSources(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(now, p) {
		return &selfsettings.Change{Summary: p + " is already blocked."}, nil
	}
	return &selfsettings.Change{Summary: i18n.T(h.userLang(), "hub-self_settings_sourcesblocked.block", i18n.Args{"source": p}),
		Apply: func(ctx context.Context, _ map[string]string) (string, error) {
			return h.changeBlockedSources(ctx, func(now []string) []string {
				if !slices.Contains(now, p) {
					now = append(now, p)
				}
				return now
			}, "Blocked source "+p+".")
		}}, nil
}

func (h *Manager) removeBlockedSource(ctx context.Context, id string) (*selfsettings.Change, error) {
	p := strings.TrimSpace(id)
	now, err := h.blockedSources(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(now, p) {
		return nil, fmt.Errorf("%s is not blocked (get lists the patterns)", p)
	}
	return &selfsettings.Change{Summary: i18n.T(h.userLang(), "hub-self_settings_sourcesblocked.unblock", i18n.Args{"source": p}),
		Apply: func(ctx context.Context, _ map[string]string) (string, error) {
			return h.changeBlockedSources(ctx, func(now []string) []string {
				return slices.DeleteFunc(now, func(s string) bool { return s == p })
			}, "Unblocked source "+p+".")
		}}, nil
}

// changeBlockedSources stores the patterns as change makes them of the stored ones and hands the agent filters to the
// online nodes (agentFiltersChanged); an offline one gets them when it connects (Own). done is the answer once stored.
func (h *Manager) changeBlockedSources(ctx context.Context, change func([]string) []string, done string) (string, error) {
	if h.store == nil {
		return "", errors.New("no database on this manager")
	}
	h.blockedMu.Lock() // a read, a change and a write: another change in between would be lost
	now, err := h.blockedSources(ctx)
	if err == nil {
		err = h.store.PutSetting(ctx, blockedSourcesKey, change(now))
	}
	h.blockedMu.Unlock()
	if err != nil {
		return "", err
	}
	h.agentFiltersChanged(ctx)
	return done, nil
}
