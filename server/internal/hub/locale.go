package hub

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hub/userlang"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/selfsettings"
)

// The user's language (AGENTS/protocol/i18n.md "Protocol"): the language the user chose in their apps, kept in the
// settings. Whatever the hub writes for people without a request in front of it reads in it: pushes to a device that
// gave no locale of its own, the assistant's answers, injected messages, task notifications, the bots' replies. Until
// a client says one it is the language the hub was installed in (hub.json initial_locale, #5519), else zh-Hans, what
// the hub wrote before. How the hellos move it is userlang's; the owner sets it with persona_settings ui.language; every
// change is told to every app ({type: "locale"}) and to the assistant.

const (
	userLocaleSetting    = "user_locale"
	deviceLocalesSetting = "hub.device_locales"
)

// userLangs is the state behind the user's language; mu serializes the hellos that decide it.
type userLangs struct {
	mu         sync.Mutex
	userLoaded bool          // user_locale was read (or there is no store)
	loaded     bool          // devices was read from the store
	devices    userlang.Book // each device's last locale
	pendingMu  sync.Mutex
	pending    []userlang.Report
	flushing   bool
	changed    chan struct{}
}

func (h *Hub) loadUserLang(ctx context.Context) {
	h.langs.mu.Lock()
	defer h.langs.mu.Unlock()
	h.loadUserLangLocked(ctx)
}

func (h *Hub) loadUserLangLocked(ctx context.Context) bool {
	if h.store == nil {
		h.langs.userLoaded = true
		return true
	}
	var s string
	if _, err := h.store.Setting(ctx, userLocaleSetting, &s); err != nil {
		h.logf("load %s: %v", userLocaleSetting, err)
		return false // read again at the next hello, before any decides it
	}
	h.langs.userLoaded = true
	if l := i18n.Lang(s); i18n.Valid(l) {
		h.userLocale.Store(l)
	}
	return true
}

func (h *Hub) loadDeviceLocalesLocked(ctx context.Context) bool {
	g := &h.langs
	if g.loaded {
		return true
	}
	var stored map[string]userlang.Device
	if h.store != nil {
		if _, err := h.store.Setting(ctx, deviceLocalesSetting, &stored); err != nil {
			h.logf("load %s: %v", deviceLocalesSetting, err)
			return false // read again at the next hello, without treating an error as no known devices
		}
	}
	g.devices.Load(stored)
	g.loaded = true
	return true
}

// userLang is the user's language; until a device says one, the language the hub was installed in (hub.json
// initial_locale), else zh-Hans.
func (h *Hub) userLang() i18n.Lang {
	if l, ok := h.userLocale.Load().(i18n.Lang); ok && i18n.Valid(l) {
		return l
	}
	if h.cfg != nil && i18n.Valid(h.cfg.InitialLocale) {
		return h.cfg.InitialLocale
	}
	return i18n.Default
}

// noteUserLang records what a full-role client said in client_hello (userlang.Report; At is stamped here).
// The consumer applies reports in their hub-wide message order and saves at most one snapshot per locale setting.
// The connection's own c.meta.Locale was already updated, so its replies never wait for this persistence (#6889).
func (h *Hub) noteUserLang(r userlang.Report) {
	if !i18n.Valid(r.Lang) && !i18n.Valid(r.Choice) {
		return
	}
	r.At = time.Now().UTC().Truncate(time.Second)
	if h.store == nil {
		h.writeUserLangs([]userlang.Report{r})
		return
	}
	g := &h.langs
	h.startHelloWriters()
	if !h.admitHelloReport(h.helloWrites.langsSlot, helloStoreTimeout, &h.helloWrites.langsDrop, deviceLocalesSetting) {
		return
	}
	g.pendingMu.Lock()
	g.pending = append(g.pending, r)
	g.pendingMu.Unlock()
	wakeHelloWriter(h.helloWrites.langsWake)
}

// writeUserLangs applies batch in order. Both required settings must load before any report is applied: in particular,
// an absent user locale plus a failed device-locale read must not save a first device's language over what is stored.
func (h *Hub) writeUserLangs(batch []userlang.Report) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !h.prepareUserLangs(ctx, batch) {
		return
	}
	h.writeUserLangsLoaded(ctx, batch)
}

func (h *Hub) prepareUserLangs(ctx context.Context, batch []userlang.Report) bool {
	g := &h.langs
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.userLoaded && !h.loadUserLangLocked(ctx) {
		return false
	}
	needDevices := false
	for _, r := range batch {
		needDevices = needDevices || r.Key != ""
	}
	return !needDevices || h.loadDeviceLocalesLocked(ctx)
}

func (h *Hub) writeUserLangsLoaded(ctx context.Context, batch []userlang.Report) {
	g := &h.langs
	g.mu.Lock()
	cur, set := h.userLocale.Load().(i18n.Lang)
	user, userDirty, deviceDirty := g.devices.Apply(cur, set, batch)
	if userDirty {
		h.userLocale.Store(user)
	}
	var deviceSnapshot map[string]userlang.Device
	if deviceDirty {
		deviceSnapshot = g.devices.Snapshot()
	}
	g.mu.Unlock()

	if deviceDirty && h.store != nil {
		if err := h.store.PutSetting(ctx, deviceLocalesSetting, deviceSnapshot); err != nil {
			h.logf("save %s: %v", deviceLocalesSetting, err)
		}
	}
	if userDirty && h.store != nil {
		if err := h.store.PutSetting(ctx, userLocaleSetting, string(user)); err != nil {
			h.logf("save %s: %v", userLocaleSetting, err)
		}
	}
	if userDirty {
		h.userLangChanged(user)
	}
}

// chooseUserLang makes l the user's language, the owner's choice (persona_settings ui.language) rather than a device's
// report: saved, then told like every change.
func (h *Hub) chooseUserLang(ctx context.Context, l i18n.Lang) error {
	g := &h.langs
	g.mu.Lock()
	if !g.userLoaded && !h.loadUserLangLocked(ctx) {
		g.mu.Unlock()
		return errors.New("the user's language cannot be read now: try again")
	}
	if h.store != nil {
		if err := h.store.PutSetting(ctx, userLocaleSetting, string(l)); err != nil {
			g.mu.Unlock()
			return err
		}
	}
	h.userLocale.Store(l)
	g.mu.Unlock()
	h.userLangChanged(l)
	return nil
}

// userLangChanged tells every app (the ones following the account switch to it) and the assistant (its CLAUDE.md asks
// it to answer in this language).
func (h *Hub) userLangChanged(l i18n.Lang) {
	h.logf("user language: %s", l)
	h.broadcast(map[string]any{"type": "locale", "locale": string(l)})
	h.assistantUpdated()
}

// uiLanguageSetting is persona_settings ui.language: the user's language, chosen for every device by the owner.
func (h *Hub) uiLanguageSetting() selfsettings.Setting {
	st := selfsettings.Value{Key: "ui.language", Enum: userlang.Codes(), About: prompts.UILanguageSetting(userlang.Codes()),
		Get: func(context.Context) (string, error) { return string(h.userLang()), nil },
		Put: func(ctx context.Context, v string) error { return h.chooseUserLang(ctx, i18n.Lang(v)) }}.Setting(h.userLang())
	st.Risk, st.Applies = selfsettings.RiskNormal, "every open app, at once"
	return st
}

// requestLang is the language of a request's response: its Accept-Language, else the user's.
func (h *Hub) requestLang(r *http.Request) i18n.Lang {
	if l := i18n.From(r.Context()); l != "" {
		return l
	}
	return i18n.FromRequest(r).Or(h.userLang())
}

// lang is the language of what goes to this connection: what it said in client_hello, else its upgrade request's
// Accept-Language, else the user's.
func (c *client) lang() i18n.Lang {
	c.mu.Lock()
	l := i18n.Lang(c.meta.Locale)
	c.mu.Unlock()
	if i18n.Valid(l) {
		return l
	}
	if i18n.Valid(c.acceptLang) {
		return c.acceptLang
	}
	if c.hub != nil {
		return c.hub.userLang()
	}
	return i18n.Default
}

// contextLang is the language of what ctx is doing for people: its request's (i18n.With), else the user's.
func (h *Hub) contextLang(ctx context.Context) i18n.Lang {
	if l := i18n.From(ctx); i18n.Valid(l) {
		return l
	}
	if h == nil {
		return i18n.Default
	}
	return h.userLang()
}
