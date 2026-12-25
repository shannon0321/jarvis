package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Tasks whose workers fail on one model channel with one upstream code reach Main as one message that names the
// channel and every task it hit, instead of a wave of separate faults.
func TestFaultsOfOneModelChannelReachMainAsOneChannelFault(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking})
	row := proto.Session{Launcher: "gateway", Model: "m-x", TurnError: "API Error: 403 usage_limit exceeded", TurnErrorKind: proto.TurnErrorUsageLimit}
	var signals []superviseSignal
	var ids []string
	for _, title := range []string{"First example", "Second example", "Third example"} {
		task, err := s.createTodo(ctx, title, "Check the example", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		s.superviseTodo(ctx, task.ID, "conv1", []string{"Verified"}, 0)
		g := superviseSignal{Todo: task.ID, Kind: sigWorkerFault, FaultKind: "turn_error", Key: "quota", Detail: row.TurnError, At: time.Now()}
		signals = append(signals, s.routeFaultByClass(ctx, task, g, row))
		ids = append(ids, task.ID)
	}
	if signals[0].Channel != "403_quota" || !signals[0].NotBefore.After(signals[0].At) {
		t.Fatalf("not stamped as a channel fault: %+v", signals[0])
	}
	if !s.deliverDigest(ctx, s.settings(ctx), "conv1", signals, "", time.Now()) {
		t.Fatal("digest not queued")
	}
	drainQueuedDigest(t, s, f)
	notices := f.notices()
	if len(notices) != 1 || strings.Count(notices[0], "Channel fault:") != 1 ||
		!strings.Contains(notices[0], "3 tasks failed on launcher gateway, model m-x with 403_quota ("+strings.Join(ids, ", ")+")") {
		t.Fatalf("notices: %q", notices)
	}
}
