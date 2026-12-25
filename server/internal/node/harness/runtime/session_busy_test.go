package runtime

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBackgroundWorkAndActiveTurnsHoldTheController(t *testing.T) {
	t.Parallel()
	row := proto.Session{Status: proto.StatusIdle, Background: []proto.BackgroundTask{{ID: "example"}}}
	if !SessionBusy(row) {
		t.Fatal("a running background command did not hold the controller")
	}
	row.Background = nil
	if SessionBusy(row) {
		t.Fatal("an idle session held the controller")
	}
	row.Status = proto.StatusWorking
	if !SessionBusy(row) {
		t.Fatal("an active foreground turn must drain before the reload")
	}
}
