// Package larkcli exposes the read-only Lark tools backed by the user's
// lark-cli login (L2).
package larkcli

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	adapter "github.com/shannon0321/jarvis/server/internal/larkcli"
)

const (
	ID   = "larkcli"
	Name = "Lark via lark-cli"
)

// Connector is enabled only when manager.json configures lark.cli. It owns no
// credentials; the adapter delegates all authentication to lark-cli.
type Connector struct {
	runner  *adapter.Runner
	docs    *documentInbox
	now     func() time.Time
	profile string

	inboxMu       sync.Mutex
	inboxThings   map[string]connector.InboxThing
	inboxSeen     map[string]struct{}
	inboxTopics   map[string]struct{}
	inboxAllChats map[string]struct{}
	// triageRules are the user's triage rules for lark-cli's Inbox items, in their words (options.triage_rules): the
	// Inbox's triage reads them instead of the global inbox.rules.
	triageRules       string
	inboxState        persistedInboxState
	inboxStateLoaded  bool
	inboxCollecting   bool
	inboxStore        StateStore
	inboxPrefer       string
	gatewayAvailable  func(context.Context) bool
	inboxPoll         time.Duration
	inboxPageLimit    int
	inboxDirectOffset int

	// chatRecords are the chats' own records a conversation page read (threads.go conversationChat), by chat id.
	recordsMu   sync.Mutex
	chatRecords map[string]chatRecord

	mu      sync.Mutex
	pending *adapter.LoginProcess
}

// New creates the built-in connector from the configured CLI runner.
func New(cfg adapter.Config) *Connector {
	c := &Connector{runner: adapter.New(cfg), docs: newDocumentInbox(), profile: cfg.Profile, inboxPoll: cfg.InboxPoll, inboxPageLimit: cfg.InboxPageLimit}
	if c.inboxPoll <= 0 {
		c.inboxPoll = inboxPollDefault
	}
	if c.inboxPoll < inboxPollMinimum {
		c.inboxPoll = inboxPollMinimum
	}
	if c.inboxPageLimit <= 0 {
		c.inboxPageLimit = inboxPageLimit
	}
	if c.inboxPageLimit > inboxPageLimitMax {
		c.inboxPageLimit = inboxPageLimitMax
	}
	return c
}

func (c *Connector) ID() string   { return ID }
func (c *Connector) Name() string { return Name }

// DisplayName is what people read: "Lark (as you)" in their language, matching the Lark page's "read as you" section.
func (c *Connector) DisplayName(ctx context.Context) string {
	return i18n.T(c.lang(ctx), "hub-connectors.larkcli_name")
}

// Profile is the effective profile used by every lark-cli invocation.
func (c *Connector) Profile() string {
	if c == nil {
		return ""
	}
	if c.profile != "" {
		return c.profile
	}
	if c.runner != nil {
		return c.runner.Profile()
	}
	return ""
}

func (c *Connector) Manifest() connector.Manifest {
	return connector.Manifest{Capabilities: []connector.Capability{connector.CapStatus, connector.CapEvents, connector.CapInbox, connector.CapOptions, connector.CapLogin, connector.CapThreads}, Kinds: []string{"dm", "bot", "mention", "group", "doc"}}
}

// Status reads the CLI version and auth status. It never includes raw command
// output, message bodies, or account tokens; the configured profile appears
// only in the localized login command shown when the user must sign in.
func (c *Connector) Status(ctx context.Context) connector.Status {
	st := connector.Status{State: connector.StateError, Via: "lark-cli"}
	if c == nil || c.runner == nil {
		return c.statusError(ctx, st, nil, adapter.KindNotInstalled)
	}
	if err := c.runner.CheckVersion(ctx); err != nil {
		return c.statusForError(ctx, st, err)
	}
	auth, err := c.runner.AuthStatus(ctx)
	if err != nil {
		return c.statusForError(ctx, st, err)
	}
	st.Account = auth.UserName
	if st.Account == "" {
		st.Account = auth.OpenID
	}
	if auth.Expired {
		return c.statusExpired(ctx, st)
	}
	if !auth.LoggedIn {
		return c.statusNotSignedIn(ctx, st)
	}
	missing := append([]string(nil), auth.MissingScopes...)
	missing = append(missing, missingRequiredScopes(auth.GrantedScopes)...)
	if c.docs != nil {
		missing = append(missing, c.docs.scopesMissing()...)
	}
	if missing = uniqueScopes(missing); len(missing) > 0 {
		return c.statusMissingScopes(ctx, st, missing, auth.AppID, auth.Brand)
	}
	st.State = connector.StateOK
	now := c.currentTime()
	if auth.RefreshWindowNeedsReminder(now) {
		st.Error = i18n.T(c.lang(ctx), "hub-connectors.expiry_reminder", i18n.Args{
			"count":   auth.DaysUntilExpiry(now),
			"command": c.loginCommand(),
		})
	}
	if c.docs != nil {
		if warning := c.docs.warning(c.lang(ctx)); warning != "" {
			if st.Error != "" {
				st.Error += " · " + warning
			} else {
				st.Error = warning
			}
		}
	}
	return st
}

func (c *Connector) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *Connector) lang(ctx context.Context) i18n.Lang { return i18n.From(ctx).Or(i18n.Default) }

func (c *Connector) statusForError(ctx context.Context, st connector.Status, err error) connector.Status {
	return c.statusError(ctx, st, err, adapter.KindOf(err))
}

func (c *Connector) statusError(ctx context.Context, st connector.Status, err error, kind adapter.ErrorKind) connector.Status {
	if e, ok := err.(*adapter.Error); ok {
		switch kind {
		case adapter.KindMissingPermission:
			return c.statusMissingScopes(ctx, st, e.MissingScopes, "", "")
		case adapter.KindNotLoggedIn:
			return c.statusNotSignedIn(ctx, st)
		case adapter.KindExpired:
			return c.statusExpired(ctx, st)
		}
	}
	st.State = connector.StateError
	switch kind {
	case adapter.KindNotInstalled:
		st.Error = i18n.T(c.lang(ctx), "hub-connectors.not_installed")
		st.Guide = []string{i18n.T(c.lang(ctx), "hub-connectors.install_guide")}
	case adapter.KindUnsupportedVersion:
		if e, ok := err.(*adapter.Error); ok {
			st.Error = i18n.T(c.lang(ctx), "hub-connectors.old_version", i18n.Args{"got": e.Version, "want": e.Minimum})
		} else {
			st.Error = i18n.T(c.lang(ctx), "hub-connectors.old_version", i18n.Args{"got": "", "want": adapter.MinimumVersion})
		}
	case adapter.KindRateLimited:
		st.State = connector.StateRateLimited
		st.Error = i18n.T(c.lang(ctx), "hub-connectors.rate_limited")
	default:
		st.Error = i18n.T(c.lang(ctx), "hub-connectors.error")
	}
	return st
}

func (c *Connector) statusNotSignedIn(ctx context.Context, st connector.Status) connector.Status {
	st.State = connector.StateNotSignedIn
	st.Error = i18n.T(c.lang(ctx), "hub-connectors.not_signed_in")
	st.Guide = []string{i18n.T(c.lang(ctx), "hub-connectors.login_guide", i18n.Args{"command": c.loginCommand()})}
	return st
}

func (c *Connector) statusExpired(ctx context.Context, st connector.Status) connector.Status {
	st.State = connector.StateNotSignedIn
	st.Error = i18n.T(c.lang(ctx), "hub-connectors.expired")
	st.Guide = []string{i18n.T(c.lang(ctx), "hub-connectors.login_guide", i18n.Args{"command": c.loginCommand()})}
	return st
}

func (c *Connector) statusMissingScopes(ctx context.Context, st connector.Status, scopes []string, appID, brand string) connector.Status {
	st.State = connector.StateNoPermission
	st.MissingScopes = uniqueScopes(scopes)
	args := i18n.Args{"scope": strings.Join(st.MissingScopes, ", ")}
	st.Error = i18n.T(c.lang(ctx), "hub-connectors.missing_permission", args)
	st.Guide = []string{i18n.T(c.lang(ctx), "hub-connectors.login_guide", i18n.Args{"command": c.loginCommand()})}
	st.GuideURL = permissionURL(appID, brand)
	return st
}

func permissionURL(appID, brand string) string {
	if strings.TrimSpace(appID) == "" {
		return ""
	}
	domain := "feishu.cn"
	if strings.EqualFold(strings.TrimSpace(brand), "lark") {
		domain = "larksuite.com"
	}
	return "https://open." + domain + "/app/" + appID + "/auth"
}

// LoginStep starts and polls lark-cli's blocking device login. The process is
// kept independently of the HTTP request so the app can poll after the start
// response has returned.
func (c *Connector) LoginStep(ctx context.Context, step string, _ map[string]string) (connector.Prompt, error) {
	switch step {
	case "":
		return c.startLogin(ctx)
	case "device":
		return c.pollLogin(ctx)
	default:
		return connector.Prompt{}, fmt.Errorf("unknown step %q", step)
	}
}

func (c *Connector) startLogin(ctx context.Context) (connector.Prompt, error) {
	if c == nil || c.runner == nil {
		return connector.Prompt{}, &adapter.Error{Kind: adapter.KindNotInstalled}
	}
	c.cancelPending()
	p, err := c.runner.StartLogin(ctx)
	if err != nil {
		return connector.Prompt{}, err
	}
	c.mu.Lock()
	c.pending = p
	c.mu.Unlock()
	return c.loginPrompt(p.Info(), ""), nil
}

func (c *Connector) pollLogin(ctx context.Context) (connector.Prompt, error) {
	c.mu.Lock()
	p := c.pending
	c.mu.Unlock()
	if p == nil {
		return connector.Prompt{Step: "device", Error: i18n.T(c.lang(ctx), "hub-connectors.login_restart")}, nil
	}
	done, err := p.Poll()
	if !done {
		return c.loginPrompt(p.Info(), ""), nil
	}
	c.mu.Lock()
	if c.pending == p {
		c.pending = nil
	}
	c.mu.Unlock()
	if err != nil {
		return c.loginPrompt(p.Info(), c.loginError(ctx, err)), nil
	}
	// The blocking CLI is the source of truth for completion. Read status once
	// here so connector status and the app's completed prompt change together.
	auth, statusErr := c.runner.AuthStatus(ctx)
	if statusErr != nil {
		return c.loginPrompt(p.Info(), c.loginError(ctx, statusErr)), nil
	}
	if !auth.LoggedIn {
		return c.loginPrompt(p.Info(), i18n.T(c.lang(ctx), "hub-connectors.login_not_complete")), nil
	}
	account := auth.UserName
	if account == "" {
		account = auth.OpenID
	}
	return connector.Prompt{Done: true, Account: account}, nil
}

func (c *Connector) loginPrompt(info adapter.LoginInfo, err string) connector.Prompt {
	return connector.Prompt{Step: "device", Kind: connector.PromptDeviceCode, URL: info.URL, UserCode: info.UserCode, Interval: 2, Error: err}
}

func (c *Connector) loginError(ctx context.Context, err error) string {
	if adapter.KindOf(err) == adapter.KindTimeout {
		return i18n.T(c.lang(ctx), "hub-connectors.login_timeout")
	}
	return i18n.T(c.lang(ctx), "hub-connectors.login_failed")
}

func (c *Connector) cancelPending() {
	c.mu.Lock()
	p := c.pending
	c.pending = nil
	c.mu.Unlock()
	if p != nil {
		p.Cancel()
	}
}

// Run gives Registry a lifecycle hook so a manager shutdown cancels a pending
// device login and never leaves lark-cli running after the connector stops.
func (c *Connector) Run(ctx context.Context) {
	<-ctx.Done()
	c.cancelPending()
}

// Logout cancels a pending login and asks lark-cli to remove the selected
// profile's user login.
func (c *Connector) Logout(ctx context.Context) error {
	if c == nil || c.runner == nil {
		return &adapter.Error{Kind: adapter.KindNotInstalled}
	}
	c.cancelPending()
	return c.runner.AuthLogout(ctx)
}

func (c *Connector) loginCommand() string {
	command := "lark-cli"
	profile := c.profile
	if profile == "" && c.runner != nil {
		profile = c.runner.Profile()
	}
	if profile != "" {
		command += " --profile " + commandArg(profile)
	}
	return command + " auth login --scope " + commandArg(strings.Join(adapter.ReadAsMeScopes, " "))
}

func commandArg(value string) string {
	if value != "" {
		safe := true
		for _, r := range value {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-.", r)) {
				safe = false
				break
			}
		}
		if safe {
			return value
		}
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func missingRequiredScopes(granted []string) []string {
	have := make(map[string]struct{}, len(granted))
	for _, scope := range granted {
		have[strings.TrimSpace(scope)] = struct{}{}
	}
	var missing []string
	for _, scope := range adapter.ReadAsMeScopes {
		if _, ok := have[scope]; !ok {
			missing = append(missing, scope)
		}
	}
	return missing
}

func uniqueScopes(scopes []string) []string {
	seen := make(map[string]struct{}, len(scopes))
	result := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" {
			continue
		}
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		result = append(result, scope)
	}
	return result
}
