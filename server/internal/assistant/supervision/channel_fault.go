package supervision

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ChannelGather is the window a channel fault waits in for the same outage's other tasks, so a burst of them reaches
// its recipient as one message (one wake) that names the channel once.
const ChannelGather = 20 * time.Second

// channelWide reports whether failure code (workerror.TurnCode) is the model channel's rather than one run's: an HTTP
// refusal, a quota or usage limit, a restriction, a sign-in or a model route; not a transient or unknown error.
func channelWide(code string) bool {
	switch {
	case code == "" || code == "turn_error" || code == proto.TurnErrorTransient || strings.HasPrefix(code, "5"):
		return false
	case strings.HasPrefix(code, "4"):
		return true
	}
	return strings.Contains(code, "quota") || strings.Contains(code, "restricted") || code == "rate_limited" ||
		code == proto.TurnErrorUsageLimit || code == proto.TurnErrorNotLoggedIn || code == proto.TurnErrorAuthFailed ||
		code == proto.TurnErrorModelRoute
}

// StampChannel marks turn_error fault g of run row with its model channel and failure code when that code is
// channel-wide, and holds it to the end of its ChannelGather window (now's), which every fault of the same burst
// shares, so they go out together.
func StampChannel(g Signal, row proto.Session, code string, now time.Time) Signal {
	if g.FaultKind != "turn_error" || row.Launcher == "" || !channelWide(code) {
		return g
	}
	g.Launcher, g.Model, g.Channel = row.Launcher, row.Model, code
	if end := now.Truncate(ChannelGather).Add(ChannelGather); end.After(g.NotBefore) {
		g.NotBefore = end
	}
	return g
}

// ChannelFault is g's channel fault as a supervision message names it; nil for any other signal.
func (g Signal) ChannelFault() *prompts.SuperviseChannelFault {
	if g.Channel == "" {
		return nil
	}
	return &prompts.SuperviseChannelFault{Launcher: g.Launcher, Model: g.Model, Code: g.Channel}
}
