package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/connector/github"
	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Connectors: each source of the user's information plugs in as a connector, and the hub's pipes pick up what it
// implements — the assistant's tools (writes behind the gate), Settings › Connectors' status, realtime kicks
// (internal/connector).

// addConnector registers c, refusing one that offers a tool the hub has itself ("kb_search", "phone_…"): calls go
// to the connector first. A connector may share a prefix with the hub's tools ("lark") as long as it does not offer
// them; the hub's own then move to it (docs/extensions/connectors.md M4).
func (h *Manager) addConnector(c connector.Connector) error {
	for _, t := range connector.ToolNames(c) {
		for _, b := range h.builtinTools() {
			if t == b || strings.HasSuffix(b, "_") && strings.HasPrefix(t, b) {
				return fmt.Errorf("connector %q: %s would shadow the hub's own", c.ID(), t)
			}
		}
	}
	return h.connectors.Add(c)
}

// builtinTools are the names of every tool the hub offers besides connectors', whether or not it is set up to offer
// them now (the phone's by their prefix: they come and go with the app), the assistant's as it last listed them (none
// while it has not connected yet: connectors register as the hub starts, and do not wait for it).
func (h *Manager) builtinTools() []string {
	names := []string{"phone_"}
	for _, t := range h.assistantToolsNow() {
		names = append(names, t.Name)
	}
	return names
}

// connectorChanged is a connector's realtime event: collect the inbox soon.
func (h *Manager) connectorChanged(id string, scope connector.Scope) {
	switch scope {
	case connector.ScopeInbox:
		h.kickInbox()
	}
}

// callConnector runs a connector's tool for an agent or assistant conversation (by: none when the user acts in a
// connector's thread); a write the gate leaves to the user is asked on the phone in that conversation.
func (h *Manager) callConnector(ctx context.Context, by asker, name string, args json.RawMessage) proto.ToolResult {
	h.requestLarkCLIRecovery(ctx)
	if inSpace(h.askerCwd(by)) { // a space conversation's writes: on the phone each time (hubglue.go inSpace)
		ctx = connector.ConfirmEach(ctx)
	}
	// The ledger of what went out (sent_ledger.go) is told of the write with this ctx: who asked, and the card the user answered.
	trace := &sentTrace{by: by}
	ctx = context.WithValue(ctx, sentTraceKey{}, trace)
	return h.connectors.Call(ctx, name, args, func(ctx context.Context, summary string, input json.RawMessage) bool {
		r, id := h.approveCard(ctx, by, name, summary, input)
		trace.card, trace.answeredBy = id, r.AnsweredBy
		return r.Allow != nil && *r.Allow
	})
}

// connectorSettingsKey holds the user's switch per connector, their own settings and the feeds turned off:
// {"switch": {"telegram": true}, "options": {"github": {"ci": "mine"}}, "inbox": {"telegram": false}}.
const connectorSettingsKey = "connectors"

type connectorSettings struct {
	Switch  map[string]bool            `json:"switch,omitempty"`
	Options map[string]json.RawMessage `json:"options,omitempty"`
	// Inbox is its feed the user turned on or off (connector.SetFeed); one not here is on.
	Inbox map[string]bool `json:"inbox,omitempty"`
}

// applyConnectorOptions gives a connector its options and keeps them for the next start.
func (h *Manager) applyConnectorOptions(ctx context.Context, id string, raw json.RawMessage) error {
	if id == "larkcli" && h.larkCLIRecovery.preferencesUnread.Load() {
		h.requestLarkCLIRecovery(ctx)
		return errConnectorSettingsUnread
	}

	if id == "larkcli" {
		h.larkCLIRefreshMu.Lock()
		defer h.larkCLIRefreshMu.Unlock()
		if h.larkCLIRecovery.preferencesUnread.Load() {
			return errConnectorSettingsUnread
		}
	}
	o, ok := connector.As[connector.Options](h.connectors.Get(id))
	if !ok {
		return fmt.Errorf("%s has no settings", id)
	}
	if err := o.SetOptions(raw); err != nil {
		return err
	}
	if h.store != nil {
		var cs connectorSettings
		if _, err := h.store.Setting(ctx, connectorSettingsKey, &cs); err != nil {
			return err
		}
		if cs.Options == nil {
			cs.Options = map[string]json.RawMessage{}
		}
		cs.Options[id] = o.Options()
		if err := h.store.PutSetting(ctx, connectorSettingsKey, cs); err != nil {
			return err
		}
	}
	h.kickInbox()
	return nil
}

// setConnectorEnabled switches a connector and keeps the choice for the next start. A switch that changes an
// extension's connector restarts that extension (connectorSwitched): its program learns which connectors are on only
// at initialize.
func (h *Manager) setConnectorEnabled(ctx context.Context, id string, on bool) error {
	if id == "larkcli" && h.larkCLIRecovery.preferencesUnread.Load() {
		h.requestLarkCLIRecovery(ctx)
		return errConnectorSettingsUnread
	}

	if id == "larkcli" {
		h.larkCLIRefreshMu.Lock()
		defer h.larkCLIRefreshMu.Unlock()
		if h.larkCLIRecovery.preferencesUnread.Load() {
			return errConnectorSettingsUnread
		}
	}

	was := h.connectors.Enabled(id)
	err := h.connectors.SetEnabled(id, on)
	if err != nil {
		return err
	}
	if id == "wechat" {
		defer h.sendReport()
	}
	if was != on {
		h.auditConnector(ctx, id, auditConnectorEnabled, map[string]any{"enabled": on})
	}
	if h.store != nil {
		var cs connectorSettings
		if _, err := h.store.Setting(ctx, connectorSettingsKey, &cs); err != nil {
			return err
		}
		if cs.Switch == nil {
			cs.Switch = map[string]bool{}
		}
		cs.Switch[id] = on
		if err := h.store.PutSetting(ctx, connectorSettingsKey, cs); err != nil {
			return err
		}
	}
	if was != on {
		// After the choice is kept: the restart registers the connector again with the switch it reads from there
		// (addExtensionConnector).
		h.extensions.connectorSwitched(ctx, id, on)
	}
	return nil
}

// restoreConnectorSwitches applies the user's switches before the connectors start. One the user never switched is
// on, unless it was added to start off (addConnectorOff: a built-in plugin's waits for the user to turn it on).
func (h *Manager) restoreConnectorSwitches(ctx context.Context) {
	cs, err := h.readConnectorSettings(ctx)
	if err != nil {
		h.logf("connectors: settings: %v", err)
	}
	for _, c := range h.connectors.All() {
		if c.ID() == "larkcli" {
			h.larkCLIRecovery.preferencesUnread.Store(err != nil)
			if err != nil {
				h.deferLarkCLIRecovery()
				_ = h.connectors.SetEnabled(c.ID(), false)
				_ = h.connectors.SetFeed(c.ID(), connector.FeedInbox, false)
				continue
			}
		}
		h.restoreSwitchesOf(c, cs)
	}
}

const connectorSettingsReadTimeout = 5 * time.Second

// readConnectorSettings distinguishes missing/default preferences from an unread
// record. Decode only into a temporary value and bound database I/O.
func (h *Manager) readConnectorSettings(ctx context.Context) (connectorSettings, error) {
	var cs connectorSettings
	if h.store != nil {
		readCtx, cancel := context.WithTimeout(ctx, connectorSettingsReadTimeout)
		defer cancel()
		if _, err := h.store.Setting(readCtx, connectorSettingsKey, &cs); err != nil {
			return connectorSettings{}, err
		}
	}
	return cs, nil
}

func (h *Manager) connectorSettings(ctx context.Context) connectorSettings {
	cs, err := h.readConnectorSettings(ctx)
	if err != nil {
		h.logf("connectors: settings: %v", err)
	}
	return cs
}

// connectorOn says whether the user wants connector id on (their switch, or its default).
func (h *Manager) connectorOn(cs connectorSettings, id string) bool {
	on, chosen := cs.Switch[id]
	if !chosen {
		on = !h.connectorsOff[id]
	}
	return on
}

func (h *Manager) restoreSwitchesOf(c connector.Connector, cs connectorSettings) {
	if raw, ok := cs.Options[c.ID()]; ok {
		if o, ok := connector.As[connector.Options](c); ok {
			if err := o.SetOptions(raw); err != nil {
				h.logf("connectors: %s settings: %v", c.ID(), err)
			}
		}
	}
	if on, ok := cs.Inbox[c.ID()]; ok && !on {
		if err := h.connectors.SetFeed(c.ID(), connector.FeedInbox, false); err != nil {
			h.logf("connectors: %s %s: %v", c.ID(), connector.FeedInbox, err)
		}
	}
	if !h.connectorOn(cs, c.ID()) {
		_ = h.connectors.SetEnabled(c.ID(), false)
	}
}

// connectorSecrets is where connector id keeps its secret (connector.Secrets): one row of connector_secrets, sealed
// with secret.key like launchers' keys and mail passwords. Each connector is handed its own; the plain text is only
// ever in memory.
type connectorSecrets struct {
	h  *Manager
	id string
}

func (h *Manager) secretsFor(id string) connector.Secrets { return connectorSecrets{h: h, id: id} }

var errNoDatabase = errors.New("no database: nothing can be kept")

func (s connectorSecrets) Load(ctx context.Context) ([]byte, error) {
	st, _ := s.h.store.(secretStore)
	if st == nil {
		return nil, errNoDatabase
	}
	sealed, ok, err := st.ConnectorSecret(ctx, s.id)
	if err != nil || !ok {
		return nil, err
	}
	plain, err := s.h.openKey(sealed)
	if err != nil {
		return nil, fmt.Errorf("%s: the stored secret does not open (secret.key replaced?)", s.id)
	}
	return []byte(plain), nil
}

func (s connectorSecrets) Save(ctx context.Context, data []byte) error {
	st, _ := s.h.store.(secretStore)
	if st == nil {
		return errNoDatabase
	}
	sealed, err := s.h.sealKey(string(data))
	if err != nil {
		return err
	}
	if err := st.PutConnectorSecret(ctx, s.id, sealed); err != nil {
		return err
	}
	if s.id == "wechat" {
		return s.h.reportWeChatIdentity(ctx, data)
	}
	return nil
}

func (s connectorSecrets) Delete(ctx context.Context) error {
	st, _ := s.h.store.(secretStore)
	if st == nil {
		return nil
	}
	if err := st.DeleteConnectorSecret(ctx, s.id); err != nil {
		return err
	}
	if s.id == "wechat" {
		return s.h.reportWeChatIdentity(ctx, nil)
	}
	return nil
}

// startConnectors registers the connectors, applies the user's switches and runs them.
func (h *Manager) startConnectors(ctx context.Context) {
	// Recovery cannot replace the placeholder until options and switches have
	// been restored, before Registry.Start can launch its watchers.
	h.larkCLIRefreshMu.Lock()
	defer func() { h.larkCLIRefreshMu.Unlock(); h.requestLarkCLIRecovery(ctx) }()
	if h.cfg.Lark.CLI != nil {
		h.larkCLIRecovery.preferencesUnread.Store(true)
	}
	h.registerConnectors()
	h.attachExtensions(ctx) // the plugins' connectors, after the hub's own: those ids are taken
	h.migrateIMessage(ctx)  // manager.json's imessage.machine into Settings › Extensions › Messages, once (imessage_extension.go)
	h.applyIMessage()       // Messages on the Mac picked there, else manager.json's
	h.restoreConnectorSwitches(ctx)
	h.restoreGitHubSource(ctx)
	h.connectors.Start(ctx, h.connectorChanged, h.logf) // GitHub's old muted repositories move when the manager connects
}

// registerConnectors registers the connectors hub.json sets up.
func (h *Manager) registerConnectors() {
	// GitHub on every hub: hub.json's github.auth.from_machine reads that computer's gh login; without it (or
	// before it) the user signs in from the app with the device flow (connector/github/login.go).
	gh := github.Config{}
	if h.cfg.GitHub != nil {
		gh = *h.cfg.GitHub
	}
	if _, err := gh.HTTPClient(0); err != nil {
		h.logf("github: %v (every GitHub request fails until it is fixed)", err)
	}
	var ghc *github.Connector
	if gh.Configured() {
		name := gh.Auth.FromMachine
		if m := h.localMachine(name); m != nil {
			name = m.name()
		}
		ghc = github.New(gh, name, h.ghToken(gh.Auth.FromMachine))
	} else {
		ghc = github.New(gh, "", nil)
	}
	ghc.UseSecrets(h.secretsFor("github"))
	if err := h.addConnector(ghc); err != nil {
		h.logf("github connector: %v", err)
	}
	// lark-cli is a separate source from the optional Lark gateway extension. It
	// is deliberately absent when lark.cli is unset, preserving existing hubs.
	if h.cfg.Lark.CLI != nil {
		profile, err := h.resolveLarkCLIProfile(context.Background())
		if err != nil {
			h.deferLarkCLIRecovery()
			h.logf("larkcli profile resolve: %v", err)
		}
		lc := h.newLarkCLIConnector(profile)
		if err := h.addConnector(lc); err != nil {
			h.logf("larkcli connector: %v", err)
		}
	}
	// Messages (imessage) is registered once the extensions are there: its Mac is the extension's, else manager.json's
	// (applyIMessage, startConnectors).
}

// ghToken reads the token of machine's gh login (credential.gh_token); it never goes to a log.
func (h *Manager) ghToken(machine string) github.TokenSource {
	return func(ctx context.Context, host string) (string, error) {
		m := h.localMachine(machine)
		if m == nil {
			return "", github.ErrNoMachine
		}
		var out struct {
			Token string `json:"token"`
		}
		err := m.call(ctx, "credential.gh_token", map[string]any{"host": host}, &out)
		var re *rpc.Error
		switch {
		case errors.Is(err, errOffline):
			return "", github.ErrOffline
		case errors.As(err, &re) && strings.HasPrefix(re.Message, "unknown method"):
			return "", github.ErrNodeTooOld
		case errors.As(err, &re) && re.Code == proto.CodeNoGh:
			return "", github.ErrNoGh
		case errors.As(err, &re) && re.Code == proto.CodeNotSignedIn:
			return "", github.ErrNotSignedIn
		case err != nil:
			return "", fmt.Errorf("%s: %s", m.name(), github.Scrub(err.Error()))
		case out.Token == "":
			return "", github.ErrNotSignedIn
		}
		return out.Token, nil
	}
}

// ---- where tools and inbox items come from, for Settings › Wiring ----

// The kinds of a WiringSource.
const (
	WiringConnector = "connector"
	WiringComputer  = "computer" // computer use (Cua)
	WiringBrowser   = "browser"  // the browser (ego)
	WiringNativeMCP = "native"   // an extension's own MCP server, which the assistant's Claude runs itself
)

// WiringSource is one of them, as the manager already holds it: no computer, program or account is asked.
type WiringSource struct {
	ID, Name, Kind string
	// Extension contributes it ("" built in), and can switch it with the point's contribution.
	Extension, Point string
	State            string // a connector's state; "" when nothing says
	Enabled          bool
	Inbox            bool // a connector the inbox pulls from, with that switched on
	Pulls            bool // a connector the inbox can pull from
	LastSync         time.Time
	LastEvent        time.Time
	Tools            []string // every tool it offers, listed or not
	Confirm          []string // the tools that always ask first
	Machines         []string // the computers computer use or the browser is switched on for
}

// WiringSources are the connectors, computer use, the browser and the extensions' own MCP servers. false: the
// extensions are not loaded yet, so there is nothing to say either way.
func (h *Manager) WiringSources(ctx context.Context) ([]WiringSource, bool) {
	select {
	case <-h.started:
	default:
		return nil, false
	}
	var out []WiringSource
	contributed := map[string]string{} // connector id → the extension that contributes it
	var native []WiringSource
	if h.extensions != nil && h.extensions.reg != nil {
		for _, p := range h.extensions.reg.List() {
			if p.Manifest == nil {
				continue
			}
			for _, id := range p.Manifest.Items("connectors") {
				contributed[id] = p.Record.ID
			}
			if !p.Record.Enabled || p.Problem != "" {
				continue
			}
			for _, m := range p.Manifest.MCPServers() {
				if !slices.ContainsFunc(native, func(s WiringSource) bool { return s.ID == m.ID }) {
					native = append(native, WiringSource{ID: m.ID, Name: m.ID, Kind: WiringNativeMCP, Extension: p.Record.ID, Enabled: true})
				}
			}
		}
	}
	if h.connectors != nil {
		for _, c := range h.connectors.All() {
			st := connector.StatusOf(ctx, c) // held in memory or saved by the connector: no connector is asked
			m := c.Manifest()
			s := WiringSource{ID: c.ID(), Name: connector.DisplayName(ctx, c), Kind: WiringConnector, State: st.State,
				Enabled: h.connectors.Enabled(c.ID()), LastSync: st.LastSync, LastEvent: st.LastEvent,
				Pulls: m.Has(connector.CapInbox) || m.InboxSwitch, Tools: connector.ToolNames(c)}
			s.Inbox = s.Pulls && h.connectors.Feeds(c.ID(), connector.FeedInbox)
			for _, t := range s.Tools {
				if m.AlwaysConfirms(t) {
					s.Confirm = append(s.Confirm, t)
				}
			}
			if ext := contributed[c.ID()]; ext != "" {
				s.Extension, s.Point = ext, "connectors"
			}
			out = append(out, s)
		}
	}
	for _, p := range []struct {
		id, kind, name string
		tools          []string
	}{
		{cuaExtensionID, WiringComputer, "Cua", []string{"computer_state", "computer_run"}},
		{egoExtensionID, WiringBrowser, "ego", []string{"browser_run", "browser_look"}},
	} {
		if s := h.machineExtension(p.id); s.On {
			name := p.name
			if x := h.extensionRecord(p.id); x != nil && x.Manifest != nil && x.Manifest.Name != "" {
				name = x.Manifest.Name
			}
			out = append(out, WiringSource{ID: p.id, Name: name, Kind: p.kind, Extension: p.id, Enabled: true,
				Tools: p.tools, Machines: slices.Clone(s.Machines)})
		}
	}
	return append(out, native...), true
}

// extensionRecord is a snapshot of the extension id, nil when there is none.
func (h *Manager) extensionRecord(id string) *extension.Extension {
	if h.extensions == nil || h.extensions.reg == nil {
		return nil
	}
	return h.extensions.reg.Snapshot(id)
}
