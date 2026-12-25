package supervision

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestOnlyAChannelWideTurnErrorIsStampedAndHeldToItsBurstsEnd(t *testing.T) {
	t.Parallel()
	row := proto.Session{Launcher: "gateway", Model: "m-x"}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	end := at.Truncate(ChannelGather).Add(ChannelGather)
	for code, wide := range map[string]bool{"403_quota": true, "400_restricted": true, "401": true, "usage_limit": true, "not_logged_in": true,
		"rate_limited": true, "500": false, "turn_error": false, proto.TurnErrorTransient: false, "": false} {
		g := StampChannel(Signal{Kind: "worker_fault", FaultKind: "turn_error"}, row, code, at)
		if (g.Channel != "") != wide || wide && (g.Launcher != "gateway" || g.Model != "m-x" || !g.NotBefore.Equal(end) || g.ChannelFault().Code != code) {
			t.Errorf("%q: %+v", code, g)
		}
	}
	later := StampChannel(Signal{FaultKind: "turn_error"}, row, "403_quota", at.Add(ChannelGather/3))
	if !later.NotBefore.Equal(end) && at.Add(ChannelGather/3).Before(end) {
		t.Errorf("a fault of the same burst is released apart: %v vs %v", later.NotBefore, end)
	}
	for _, g := range []Signal{
		StampChannel(Signal{FaultKind: "start_failed"}, row, "403_quota", at),
		StampChannel(Signal{FaultKind: "turn_error"}, proto.Session{}, "403_quota", at),
	} {
		if g.Channel != "" || g.ChannelFault() != nil || !g.NotBefore.IsZero() {
			t.Errorf("stamped: %+v", g)
		}
	}
}
