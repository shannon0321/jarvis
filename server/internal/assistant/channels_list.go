package assistant

import (
	"context"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// ---- the channels as the hub has them ----

// channelsNow is the hub's list of the channels (channels.list), kept a few seconds: for what looks often (a run's
// sink every second, every card and turn's end).
func (s *Service) channelsNow(ctx context.Context) ([]channel.View, error) {
	c := &s.chans
	c.mu.Lock()
	if c.list != nil && time.Since(c.listAt) < 3*time.Second {
		out := c.list
		c.mu.Unlock()
		return out, nil
	}
	c.mu.Unlock()
	return s.channelsFresh(ctx)
}

// channelsFresh is the hub's list of the channels now (the app's pages: a switch just changed shows at once).
func (s *Service) channelsFresh(ctx context.Context) ([]channel.View, error) {
	c := &s.chans
	var res struct {
		Channels []channel.View `json:"channels"`
	}
	if err := s.appCall(ctx, AppChannels, ChannelsList, map[string]any{}, &res); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.list, c.listAt = res.Channels, time.Now()
	c.mu.Unlock()
	return res.Channels, nil
}

// forgetChannelList: a switch or binding changed: the next look asks the hub again.
func (s *Service) forgetChannelList() {
	s.chans.mu.Lock()
	s.chans.list = nil
	s.chans.mu.Unlock()
}

// pluginChannel is channel id when a plugin contributes it (false when there is no such channel now, or the hub
// could not be asked).
func (s *Service) pluginChannel(ctx context.Context, id string) (channel.View, bool) {
	v, ok, _ := s.pluginChannelNow(ctx, id)
	return v, ok
}

// pluginChannelNow is pluginChannel telling the hub not answering (an error) from no such channel (false).
func (s *Service) pluginChannelNow(ctx context.Context, id string) (channel.View, bool, error) {
	list, err := s.channelsNow(ctx)
	if err != nil {
		return channel.View{}, false, err
	}
	for _, v := range list {
		if v.ID == id && v.Source == channel.SourcePlugin && (v.Kind == channel.KindIM || v.Kind == channel.KindMention) {
			return v, true, nil
		}
	}
	return channel.View{}, false, nil
}

// botLang is the language of what the bots and the channels write: the request's when the context carries one (the
// app's request, withRequestLang), else the user's (AGENTS/protocol/i18n.md "Protocol"), zh-Hans while no client has said one.
func (s *Service) botLang(ctx context.Context) i18n.Lang {
	if l := i18n.From(ctx); l != "" {
		return l
	}
	return i18n.Lang(s.hello(ctx).Locale).Or(i18n.Default)
}

// withRequestLang is r with its Accept-Language (the hub relays the app's headers) in its context, for botLang.
func withRequestLang(r *http.Request) *http.Request {
	if l := i18n.FromRequest(r); l != "" {
		return r.WithContext(i18n.With(r.Context(), l))
	}
	return r
}

// channelList is every channel as the app sees it: the hub's list with what is the assistant's filled in.
func (s *Service) channelList(ctx context.Context) ([]channel.View, error) {
	list, err := s.channelsFresh(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]channel.View, len(list))
	for i, v := range list {
		out[i] = s.filledChannel(ctx, v)
	}
	return out, nil
}

// filledChannel is v with its target, and a plugin channel's features.
func (s *Service) filledChannel(ctx context.Context, v channel.View) channel.View {
	switch {
	case v.Source == channel.SourcePlugin && (v.Kind == channel.KindIM || v.Kind == channel.KindMention) && v.Installed:
		c := &s.chans
		c.mu.Lock()
		s.loadChannelsLocked(ctx)
		pref := s.channelPrefLocked(v.ID)
		t := channel.Target{Kind: channel.TargetMain}
		if v.Kind == channel.KindMention {
			t.Kind = channel.TargetNew
		}
		if pref.Target != nil {
			t = *pref.Target
		}
		features := channel.PluginFeatures(s.botLang(ctx), v.Capabilities, pref.Features)
		c.mu.Unlock()
		if t.Kind == channel.TargetConversation && t.Title == "" {
			t.Title = s.conversationTitle(ctx, t.MachineID, t.SessionID)
		}
		v.Target = &t
		if v.Kind == channel.KindIM {
			v.Features = features
		}
	}
	return v
}

// conversationTitle is how a conversation is called in the channel's settings.
func (s *Service) conversationTitle(ctx context.Context, machine, session string) string {
	c, ok := s.session(ctx, machine, session)
	if !ok {
		return ""
	}
	return conversationName(c, s.settings(ctx).Main)
}
