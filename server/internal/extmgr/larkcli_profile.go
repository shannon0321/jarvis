package extmgr

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	larkcliconnector "github.com/shannon0321/jarvis/server/internal/connector/larkcli"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	larkcliadapter "github.com/shannon0321/jarvis/server/internal/larkcli"
)

const (
	legacyBotSettingsKey = "bots.feishu"
	larkCLIRecoveryRetry = 5 * time.Second
)

var errConnectorSettingsUnread = i18n.Err("hub-connectors.settings_unavailable")

// Scheduling never waits on the registry/connector locks: a CLI callback may
// hold its own Inbox lock. Only one recovery runs, with a cooldown after failure.
type larkCLIRecovery struct {
	needed            atomic.Bool
	running           atomic.Bool
	after             atomic.Int64
	preferencesUnread atomic.Bool
	publishing        atomic.Bool
}

func (h *Manager) deferLarkCLIRecovery() {
	h.larkCLIRecovery.after.Store(time.Now().Add(larkCLIRecoveryRetry).UnixNano())
	h.larkCLIRecovery.needed.Store(true)
}

func (h *Manager) requestLarkCLIRecovery(ctx context.Context) {
	if h == nil || h.cfg == nil || h.cfg.Lark.CLI == nil || !h.larkCLIRecovery.needed.Load() {
		return
	}
	if h.ctx != nil {
		ctx = h.ctx // recovery belongs to the manager, not a completed HTTP request
	}
	if ctx == nil || ctx.Err() != nil || time.Now().UnixNano() < h.larkCLIRecovery.after.Load() ||
		!h.larkCLIRecovery.running.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer h.larkCLIRecovery.running.Store(false)
		_ = h.refreshLarkCLIConnector(ctx)
	}()
}

// CLI invocation needs both its account and the independent connector choices.
// An explicit manager profile identifies the account, but cannot enable a
// connector whose durable enabled/feed choices are still unread.
func (h *Manager) larkCLIExecutionProfile(ctx context.Context) (string, error) {
	if h.larkCLIRecovery.preferencesUnread.Load() || h.larkCLIRecovery.publishing.Load() {
		h.requestLarkCLIRecovery(ctx)
		return "", errConnectorSettingsUnread
	}
	return h.resolveLarkCLIProfile(ctx)
}

// resolveLarkCLIProfile distinguishes a known default profile from unread settings.
// The manager.json override already identifies the account and remains available during a store outage.
func (h *Manager) resolveLarkCLIProfile(ctx context.Context) (string, error) {
	if h == nil || h.cfg == nil || h.cfg.Lark.CLI == nil {
		return "", nil
	}
	if profile := strings.TrimSpace(h.cfg.Lark.CLI.Profile); profile != "" {
		return profile, nil
	}
	if h.store == nil {
		return "", nil
	}
	var legacy struct {
		LarkCLIProfile string `json:"larkcli_profile"`
	}
	ok, err := h.store.Setting(ctx, legacyBotSettingsKey, &legacy)
	if err != nil {
		return "", errConnectorSettingsUnread
	}
	if ok {
		if profile := strings.TrimSpace(legacy.LarkCLIProfile); profile != "" {
			return profile, nil
		}
	}
	return "", nil
}

// newLarkCLIConnector builds the connector for an effective profile with its
// Inbox wiring (state store, gateway preference), so a rebuild after a profile
// change keeps the chat Inbox working.
func (h *Manager) newLarkCLIConnector(profile string) *larkcliconnector.Connector {
	cli := h.cfg.Lark.CLI
	var lc *larkcliconnector.Connector
	lc = larkcliconnector.New(larkcliadapter.Config{Bin: cli.Bin, Profile: profile,
		InboxPoll: cli.InboxPoll(), InboxPageLimit: cli.InboxPageLimit,
		ResolveProfile: func(ctx context.Context) (string, error) {
			if h.connectors.Get(larkcliconnector.ID) != lc {
				return "", errConnectorSettingsUnread // a retired instance never owns current-account calls
			}
			current, err := h.larkCLIExecutionProfile(ctx)
			if err != nil {
				return "", err
			}
			if current != profile {
				// Retained callers must not use the old connector's Inbox cursor
				// and caches for the recovered account. The replacement owns them.
				if live, ok := h.connectors.Get(larkcliconnector.ID).(*larkcliconnector.Connector); ok && live.Profile() != current {
					h.larkCLIRecovery.needed.Store(true)
					h.requestLarkCLIRecovery(ctx)
				}
				return "", errConnectorSettingsUnread
			}
			return current, nil
		}})
	lc.SetStateStore(h.store)
	lc.SetInboxSource(h.cfg.Lark.Prefer, func(ctx context.Context) bool {
		gateway := h.connectors.Get(connector.Lark)
		if gateway == nil {
			return false
		}
		return connector.StatusOf(ctx, gateway).State == connector.StateOK
	})
	return lc
}

// refreshLarkCLIConnector applies a profile change to the live registry. The
// registry's Remove/Add pair preserves the user's enabled switch and cancels a
// pending login through the connector lifecycle.
func (h *Manager) refreshLarkCLIConnector(ctx context.Context) error {
	return h.refreshLarkCLIConnectorAtPublication(ctx, nil)
}

// beforeActivation observes the published replacement before its instance switch is applied.
// Production passes nil; integration tests use this boundary for concurrent Registry.Call.
func (h *Manager) refreshLarkCLIConnectorAtPublication(ctx context.Context, beforeActivation func()) (err error) {
	if h == nil || h.cfg == nil || h.cfg.Lark.CLI == nil || h.connectors == nil {
		return nil
	}
	h.larkCLIRefreshMu.Lock()
	defer h.larkCLIRefreshMu.Unlock()
	defer func() {
		if err != nil {
			h.deferLarkCLIRecovery()
		} else {
			h.larkCLIRecovery.after.Store(0)
			h.larkCLIRecovery.needed.Store(false)
		}
	}()
	if err = ctx.Err(); err != nil {
		return err
	}
	profile, err := h.resolveLarkCLIProfile(ctx)
	if err != nil {
		return err
	}
	existing := h.connectors.Get(larkcliconnector.ID)
	if existing == nil {
		return errConnectorSettingsUnread
	}
	unread := h.larkCLIRecovery.preferencesUnread.Load()
	enabled := h.connectors.Enabled(larkcliconnector.ID)
	var cs connectorSettings
	if unread {
		cs, err = h.readConnectorSettings(ctx)
		if err != nil {
			return err
		}
		enabled = h.connectorOn(cs, larkcliconnector.ID)
	}
	same := false
	if c, ok := existing.(*larkcliconnector.Connector); ok {
		same = c.Profile() == profile
	}
	if same && !unread {
		return nil
	}
	next := h.newLarkCLIConnector(profile)
	if unread {
		if raw, ok := cs.Options[larkcliconnector.ID]; ok {
			if err = next.SetOptions(raw); err != nil {
				return err
			}
		}
	} else if options, ok := connector.As[connector.Options](existing); ok {
		if err = next.SetOptions(options.Options()); err != nil {
			return err
		}
	}
	// Unknown preferences were quarantined before Start. Keep that fence until
	// the replacement has its durable options and feed choices, then restore on/off.
	h.larkCLIRecovery.publishing.Store(true)
	defer h.larkCLIRecovery.publishing.Store(false)
	// Keep Add from starting a watcher before the new instance has its switch.
	if err = h.connectors.SetEnabled(larkcliconnector.ID, false); err != nil {
		return err
	}
	if unread {
		on, chosen := cs.Inbox[larkcliconnector.ID]
		if err = h.connectors.SetFeed(larkcliconnector.ID, connector.FeedInbox, !chosen || on); err != nil {
			return err
		}
	}
	h.connectors.Remove(larkcliconnector.ID)
	h.larkCLIRecovery.needed.Store(false) // synchronized before Add can start the new watcher
	if err = h.addConnector(next); err != nil {
		return err
	}
	if beforeActivation != nil {
		beforeActivation()
	}
	// Reapply off to the new pointer as well as preserving the registry's ID
	// switch: StatusOf uses the connector instance's disabled mark.
	if err = h.connectors.SetEnabled(larkcliconnector.ID, false); err != nil {
		return err
	}
	if unread {
		h.larkCLIRecovery.preferencesUnread.Store(false)
	}
	h.larkCLIRecovery.publishing.Store(false)
	if enabled {
		return h.connectors.SetEnabled(larkcliconnector.ID, true)
	}
	return nil
}
