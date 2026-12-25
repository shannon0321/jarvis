package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/selfsettings"
)

// persona_settings agents.blocked_codex_homes: the Codex homes kept out of Agents, per computer (proto/codex.go).
// The patterns are kept here and go to the node with node.configure codex_homes_blocked, on each of its connections
// (Own) and when they change. The node then reports its Codex inventory without them, and the hub, which keeps that
// inventory, drops what it had of them as well.

func codexHomesBlockedKey(machine string) string { return "codex_homes_blocked/" + machine }

func (h *Manager) blockedCodexHomesSetting() selfsettings.Setting {
	return selfsettings.Setting{Key: "agents.blocked_codex_homes", Title: i18n.T(h.userLang(), "hub-self_settings_codexhomes.title"),
		About: "per machine, Codex homes (CODEX_HOME) whose threads are kept out of Agents, for automations and other " +
			"programs that run Codex with a home of their own: the node does not read their rollouts or databases, does " +
			"not connect to their app-servers and lists none of their threads, and the hub forgets what it kept of them. " +
			"The machine's default Codex home is never blocked. get lists each machine's patterns",
		Value: `add: {"machine": machine id, "pattern": a path or glob starting with / or ~/ (~ is that machine's home), ` +
			`or a folder name glob starting with *, e.g. "~/.automation/*"}; remove: "<machine id>:<pattern>"`,
		Get: h.getBlockedCodexHomes, Add: h.addBlockedCodexHome, Remove: h.removeBlockedCodexHome}
}

// blockedCodexHomes are machine's patterns, never nil: node.configure takes null as "leave them as they are".
func (h *Manager) blockedCodexHomes(ctx context.Context, machine string) ([]string, error) {
	var stored []string
	if h.store != nil {
		if _, err := h.store.Setting(ctx, codexHomesBlockedKey(machine), &stored); err != nil {
			return nil, fmt.Errorf("read blocked codex homes: %w", err)
		}
	}
	if out := proto.CleanClaudeDirPatterns(stored); out != nil {
		return out, nil
	}
	return []string{}, nil
}

func (h *Manager) getBlockedCodexHomes(ctx context.Context) (string, error) {
	var b strings.Builder
	for _, m := range h.machinesNow() {
		patterns, err := h.blockedCodexHomes(ctx, m.cfg.ID)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s (%s): blocked %s\n", m.cfg.ID, m.name(), selfsettings.OrNone(strings.Join(patterns, ", ")))
	}
	if b.Len() == 0 {
		return "No machines.", nil
	}
	return b.String(), nil
}

func (h *Manager) addBlockedCodexHome(ctx context.Context, v json.RawMessage) (*selfsettings.Change, error) {
	var a struct {
		Machine string `json:"machine"`
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal(v, &a); err != nil {
		return nil, errors.New(`value must be {"machine", "pattern"}`)
	}
	m := h.localMachine(strings.TrimSpace(a.Machine))
	if m == nil {
		return nil, fmt.Errorf("no machine %q", a.Machine)
	}
	p, ok := proto.CleanDirPattern(a.Pattern)
	if !ok || !proto.ValidDirPattern(p) {
		return nil, fmt.Errorf("bad pattern %q: a path or glob starting with / or ~/, or a folder name glob starting with *", a.Pattern)
	}
	now, err := h.blockedCodexHomes(ctx, m.cfg.ID)
	if err != nil {
		return nil, err
	}
	if slices.Contains(now, p) {
		return &selfsettings.Change{Summary: p + " is already blocked on " + m.cfg.ID + "."}, nil
	}
	return &selfsettings.Change{Summary: i18n.T(h.userLang(), "hub-self_settings_codexhomes.block", i18n.Args{"machine": m.name(), "path": p}),
		Apply: func(ctx context.Context, _ map[string]string) (string, error) {
			return h.changeBlockedCodexHomes(ctx, m, func(now []string) []string {
				if !slices.Contains(now, p) {
					now = append(now, p)
				}
				return now
			}, "Blocked "+p+" on "+m.cfg.ID+".")
		}}, nil
}

func (h *Manager) removeBlockedCodexHome(ctx context.Context, id string) (*selfsettings.Change, error) {
	mid, p, ok := strings.Cut(id, ":")
	m := h.localMachine(strings.TrimSpace(mid))
	if !ok || m == nil {
		return nil, fmt.Errorf("remove takes \"<machine id>:<pattern>\", got %q", id)
	}
	p = strings.TrimRight(strings.TrimSpace(p), "/")
	now, err := h.blockedCodexHomes(ctx, m.cfg.ID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(now, p) {
		return nil, fmt.Errorf("%s is not blocked on %s (get lists the patterns)", p, m.cfg.ID)
	}
	return &selfsettings.Change{Summary: i18n.T(h.userLang(), "hub-self_settings_codexhomes.unblock", i18n.Args{"machine": m.name(), "path": p}),
		Apply: func(ctx context.Context, _ map[string]string) (string, error) {
			return h.changeBlockedCodexHomes(ctx, m, func(now []string) []string {
				return slices.DeleteFunc(now, func(s string) bool { return s == p })
			}, "Unblocked "+p+" on "+m.cfg.ID+".")
		}}, nil
}

// changeBlockedCodexHomes stores m's patterns as change makes them of the stored ones and hands them to its node when
// it is online; an offline node gets them when it connects (Own). done is the answer once stored.
func (h *Manager) changeBlockedCodexHomes(ctx context.Context, m *Machine, change func([]string) []string, done string) (string, error) {
	if h.store == nil {
		return "", errors.New("no database on this manager")
	}
	h.blockedMu.Lock() // a read, a change and a write: another change in between would be lost
	now, err := h.blockedCodexHomes(ctx, m.cfg.ID)
	if err == nil {
		now = proto.CleanClaudeDirPatterns(change(now))
		err = h.store.PutSetting(ctx, codexHomesBlockedKey(m.cfg.ID), now)
	}
	h.blockedMu.Unlock()
	if err != nil {
		return "", err
	}
	if !m.isOnline() {
		return done + " The computer is offline: it applies when it connects.", nil
	}
	patterns, err := h.blockedCodexHomes(ctx, m.cfg.ID)
	if err != nil {
		return "", err
	}
	call, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := m.call(call, "node.configure", map[string]any{"codex_homes_blocked": patterns}, nil); err != nil {
		h.logf("[%s] configure blocked codex homes: %v", m.cfg.ID, err)
		return done + " The computer did not take it now: it applies when it connects again.", nil
	}
	// The node lists its sessions again without them: the manager takes the list (it is its own) and the apps get it.
	_ = m.call(call, "sessions.list", map[string]any{}, nil)
	return done, nil
}
