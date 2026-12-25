package extmgr

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/extension/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Channels: every way of talking to Persona in one list — the apps, voice, and the chat app bots plugins contribute
// (the channel extension point). What a channel does with its messages is the assistant's (internal/assistant,
// channels*.go), and so are its routes (/api/v1/channels…, relayed); the manager keeps the transport: the list as the
// plugins and connectors have it (channels.list), the switches, binding, and sending (assistant_channels.go).

const channelSeenKeep = 512

// channelsHub is the plugins' channel programs as the hub reaches them.
type channelsHub struct {
	mu sync.Mutex
	// statuses: what the channels without a connector last said of themselves (channel.status)
	statuses map[string]*channel.StatusParams
	// seen: recent message keys for which an offline notice was already sent once.
	seen []string
	// call, when set, stands for the channels' programs (tests).
	call func(ctx context.Context, id, method string, params, out any) error
}

// botLang is the language of what the channels write: the request's when the context carries one, else the user's.
func (h *Manager) botLang(ctx context.Context) i18n.Lang {
	return i18n.From(ctx).Or(h.userLang())
}

// extensionChannel is a channel a plugin contributes, as the registry has it now.
type extensionChannel struct {
	item      channel.Item
	extension *extension.Extension
}

// extensionChannels are the channels the installed plugins contribute (switched off ones too), by id.
func (h *Manager) extensionChannels() []extensionChannel {
	if h.extensions == nil {
		return nil
	}
	var out []extensionChannel
	for _, p := range h.extensions.reg.List() {
		for _, it := range p.Manifest.Channels() {
			out = append(out, extensionChannel{item: it, extension: p})
		}
	}
	return out
}

func (h *Manager) extensionChannel(id string) (extensionChannel, bool) {
	for _, pc := range h.extensionChannels() {
		if pc.item.ID == id {
			return pc, true
		}
	}
	return extensionChannel{}, false
}

// channelList is every channel: the apps, the plugins', then the markets' not installed.
func (h *Manager) channelList(ctx context.Context) []channel.View {
	out := []channel.View{appChannel(h.botLang(ctx))}
	if v, ok := h.voiceChannel(ctx); ok {
		out = append(out, v)
	}
	for _, pc := range h.extensionChannels() {
		out = append(out, h.extensionChannelView(ctx, pc))
	}
	out = append(out, h.marketChannels(out)...)
	order := func(v channel.View) int {
		switch {
		case v.Kind == channel.KindApp:
			return 0
		case v.State == channel.StateConnected:
			return 1
		case v.State == channel.StateNotInstalled:
			return 3
		}
		return 2
	}
	slices.SortStableFunc(out, func(a, b channel.View) int { return order(a) - order(b) })
	return out
}

func appChannel(l i18n.Lang) channel.View {
	return channel.View{ID: channel.App, Name: "Persona", Kind: channel.KindApp, Source: channel.SourceBuiltin, Installed: true,
		Enabled: true, State: channel.StateConnected, Bind: channel.BindNone, ReadOnly: true,
		Description: i18n.T(l, "hub-channels.app_description"),
		Surfaces:    []string{i18n.T(l, "hub-channels.web")},
		Capabilities: channel.Capabilities{ImagesIn: true, FilesIn: true, VoiceIn: true, Format: channel.FormatMarkdown, Asks: channel.AsksButtons,
			Push: true, Typing: true, Progress: true}}
}

// voiceChannel is the first voice plugin, a switched-on one first, as a channel (it talks with its own model, so it
// does not use the hub's pipeline: listed, set up on its plugin's page).
func (h *Manager) voiceChannel(ctx context.Context) (channel.View, bool) {
	if h.extensions == nil {
		return channel.View{}, false
	}
	list := h.extensions.reg.List()
	// The built-in voice is there, off, on every hub: one that is on goes first.
	on := slices.DeleteFunc(slices.Clone(list), func(p *extension.Extension) bool { return !p.Record.Enabled })
	for _, p := range append(on, list...) {
		v := h.extensions.view(ctx, p)
		if v.Kind != "voice" {
			continue
		}
		l := h.botLang(ctx)
		out := channel.View{ID: "voice", Name: i18n.T(l, "hub-channels.voice_name"), Kind: channel.KindVoice, Source: channel.SourcePlugin, Plugin: p.Record.ID, Installed: true,
			Enabled: p.Record.Enabled, Bind: channel.BindNone, ReadOnly: true, Description: i18n.T(l, "hub-channels.voice_description"),
			Capabilities: channel.Capabilities{VoiceIn: true, Format: channel.FormatPlain, Asks: channel.AsksNone}}
		switch v.Status {
		case extensionDisabled:
			out.State = channel.StateDisabled
		case extensionNeedsSetup: // no realtime service set up yet (voice_extension.go)
			out.State = channel.StateNotConnected
		case host.StateRunning, host.StateStopped, host.StateStarting:
			out.State = channel.StateConnected
		default:
			out.State, out.Error = channel.StateError, v.Error
		}
		return out, true
	}
	return channel.View{}, false
}

func (h *Manager) extensionChannelView(ctx context.Context, pc extensionChannel) channel.View {
	it, p := pc.item, pc.extension
	caps := it.Capabilities.Normalized()
	out := channel.View{ID: it.ID, Name: it.Name, Kind: it.Kind, Source: channel.SourcePlugin, Plugin: p.Record.ID, Installed: true,
		Description: firstNonEmpty(it.Description, p.Manifest.Description), Capabilities: caps, Bind: channel.BindNone}
	on := p.Record.Enabled && p.Problem == ""
	var st connector.Status
	if it.Connector != "" {
		if c := h.connectors.Get(it.Connector); c != nil {
			on = on && h.connectors.Enabled(it.Connector)
			st = connector.StatusOf(ctx, c)
			if _, ok := connector.As[connector.Login](c); ok {
				out.Bind = it.Bind
				if out.Bind == "" {
					out.Bind = channel.BindFields
				}
			}
		} else {
			on = false
		}
	} else if s := h.channelStatus(it.ID); s != nil {
		if h.channels.call == nil && h.extensions != nil {
			if hp := h.extensions.get(p.Record.ID); hp == nil || hp.proc == nil {
				st = connector.Status{
					State: string(channel.StateError),
					Error: i18n.T(h.botLang(ctx), "hub-channels_extension.not_running", i18n.Args{"name": it.Name}),
				}
			}
		}
		if st.State == "" {
			st = connector.Status{State: string(s.State), Error: s.Error}
			if s.Account != nil {
				st.Account = s.Account.Name
			}
		}
	}
	out.Enabled = on
	switch {
	case !p.Record.Enabled:
		out.State, out.Error = channel.StateDisabled, ""
	case p.Problem != "":
		out.State, out.Error = channel.StateError, p.Problem
	case !on:
		out.State = channel.StateDisabled
	case st.State == connector.StateOK || st.State == string(channel.StateConnected):
		out.State = channel.StateConnected
	case st.State == connector.StateNotSignedIn || st.State == string(channel.StateNotConnected) || st.State == "":
		out.State, out.Error = channel.StateNotConnected, st.Error
	default:
		out.State, out.Error = channel.StateError, st.Error
	}
	if st.Account != "" {
		out.Account = &channel.Account{Name: st.Account}
	}
	if !st.LastEvent.IsZero() {
		out.LastEventAt = st.LastEvent.UTC()
	}
	return out // its target and features are the assistant's
}

// marketChannels are the channels plugins in the markets would contribute, not installed (have lists the rest).
func (h *Manager) marketChannels(have []channel.View) []channel.View {
	if h.extensions == nil {
		return nil // no plugins (a test's hub): no markets either
	}
	var out []channel.View
	seen := map[string]bool{}
	for _, v := range have {
		seen[v.ID] = true
	}
	l := h.userLang()
	for _, s := range h.marketStates() {
		if s.index == nil {
			continue
		}
		// Few entries contribute a channel, and the catalog's item is costly (translations, permission lines, every
		// contribution, whether this hub can install it): only the entries that do are built. The channel list is
		// asked for every few seconds while agents work, and building the whole catalog for it was 4.4 ms and
		// 1.1 MB a time with all catalog entries.
		var items []CatalogItem
		channelKinds := map[string]channel.Kind{}
		for i := range s.index.Extensions {
			e := &s.index.Extensions[i]
			if len(e.Parsed.Contributes["channel"]) == 0 {
				continue
			}
			for _, contribution := range e.Parsed.Channels() {
				channelKinds[contribution.ID] = contribution.Kind
			}
			if len(e.Parsed.Items("channel")) == 0 {
				continue
			}
			items = append(items, h.catalogItem(l, s, e, e.Translations()))
		}
		for _, it := range items {
			if it.Installed != "" || len(it.Contributes["channel"]) == 0 || it.Problem != "" {
				continue
			}
			for _, id := range it.Contributes["channel"] {
				if seen[id] {
					continue
				}
				kind, known := channelKinds[id]
				if !known {
					kind = channel.KindIM
				}
				seen[id] = true
				out = append(out, channel.View{ID: id, Name: it.Name, Kind: kind, Source: channel.SourceMarket, Plugin: it.ID, Market: it.Market,
					State: channel.StateNotInstalled, Bind: channel.BindNone, Description: it.Description})
			}
		}
	}
	return out
}

// enableChannel switches a plugin's channel program and its connector on or off (channels.enable).
func (h *Manager) enableChannel(ctx context.Context, id string, on bool) error {
	pc, ok := h.extensionChannel(id)
	if !ok {
		return errors.New(i18n.T(h.botLang(ctx), "hub-channels.no_channel", i18n.Args{"id": id}))
	}
	if on && !pc.extension.Record.Enabled {
		if err := h.channelExtensionSet(ctx, pc.extension.Record.ID, true); err != nil {
			return err
		}
	}
	if pc.item.Connector != "" {
		return h.setConnectorEnabled(ctx, pc.item.Connector, on)
	}
	if !on {
		return h.channelExtensionSet(ctx, pc.extension.Record.ID, false)
	}
	return nil
}

// channelExtensionSet switches a channel's extension as the user switching it by itself (setByUser): its pack, if it
// switched it off, forgets it (#1830).
func (h *Manager) channelExtensionSet(ctx context.Context, id string, on bool) error {
	h.extensions.switchMu.Lock()
	defer h.extensions.switchMu.Unlock()
	return h.setByUser(ctx, id, on, actorOf(ctx))
}

// actorOf is who changes a plugin from the channel's page, for the plugin's audit (the assistant relays the
// channels' routes: the device is not known here).
func actorOf(ctx context.Context) string {
	if a, ok := ctx.Value(actorKey{}).(string); ok && a != "" {
		return a
	}
	if p := principalOf(ctx); p.ID != "" {
		return "device:" + p.ID
	}
	return "hub token"
}

// unbindChannel undoes the binding: a plugin channel's connector signs out.
func (h *Manager) unbindChannel(ctx context.Context, id string) error {
	lang := h.botLang(ctx)
	pc, ok := h.extensionChannel(id)
	if !ok {
		return errors.New(i18n.T(lang, "hub-channels.no_channel", i18n.Args{"id": id}))
	}
	v := channel.View{Name: pc.item.Name}
	if pc.item.Connector == "" {
		return errors.New(i18n.T(lang, "hub-channels.not_bound", i18n.Args{"name": v.Name}))
	}
	c := h.connectors.Get(pc.item.Connector)
	if c == nil {
		return errors.New(i18n.T(lang, "hub-channels.not_running", i18n.Args{"name": v.Name}))
	}
	l, ok := connector.As[connector.Login](c)
	if !ok {
		return errors.New(i18n.T(lang, "hub-channels.not_bound", i18n.Args{"name": v.Name}))
	}
	return h.connectorLogout(ctx, pc.item.Connector, l) // the assistant forgets what the channel waited on
}
