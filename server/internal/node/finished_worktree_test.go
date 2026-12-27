package node

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSupervisorResumeAfterFinishedTerminalClosed(t *testing.T) {
	n, f, cwd := keptAgent(t)
	n.state.Stopped(sidA, proto.StopTaskCompleted)
	f.after(func(c herdrCall) {
		if c.Method == "tab.close" || c.Method == "pane.close" {
			f.reply("session.snapshot", snapshot([]any{map[string]any{"workspace_id": "w1", "label": "proj", "cwd": cwd}}, nil, nil, nil))
		}
	})
	if got := rounds(t, n, time.Now(), 0, testGrace); !slices.Equal(got[1], []string{"w1:p1"}) {
		t.Fatalf("closed %q", got)
	}
	if c := n.stopCause(sidA); c != proto.StopTaskCompleted {
		t.Fatalf("stop cause after the close = %q", c)
	}
	if err := n.supervisorResumeAllowed(sidA, "", "", false); err != nil {
		t.Fatalf("supervisor resume refused after the close: %v", err)
	}
	f.reset()
	f.reply("session.snapshot", snapshot([]any{map[string]any{"workspace_id": "w1", "label": "proj", "cwd": cwd}}, nil, nil, nil))
	zshInFront(f)
	n.claudeStart, n.claudeReady = 200*time.Millisecond, 200*time.Millisecond // the fake shell never runs claude
	_, _ = request(t, n, "session.start", map[string]any{"resume_session_id": sidA, "resume_automatic": true})
	if got := f.trace("tab.create", "workspace.create"); len(got) == 0 {
		t.Fatalf("the supervisor's resume opened no new tab: %q", f.trace())
	}
	var typed string
	for _, c := range f.calls() {
		if c.Method == "pane.send_input" {
			typed += str(c.Params["text"])
		}
	}
	if !strings.Contains(typed, "--resume "+sidA) {
		t.Errorf("typed %q", typed)
	}
}
