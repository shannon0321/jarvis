package node

import (
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// guidePane is a Claude in w1:p1 that a send types into: after the n-th agent.prompt (counting from 1) the screen is
// the one guideAt gives for it ("" keeps the empty box), Esc on it would bring the empty box back, and the transcript
// gets the message after the prompts in lands. It returns how many prompts and Esc presses there were.
func guidePane(t *testing.T, f *fakeHerdr, home, cwd string, guideAt func(prompt int) string, lands ...int) (prompts, escs func() int) {
	t.Helper()
	empty := screenFixture(t, "claude-2.1.312-empty-162.txt")
	emptyANSI := screenFixture(t, "claude-2.1.312-empty-162.ansi")
	f.setScreens("w1:p1", empty, emptyANSI)
	var mu sync.Mutex
	np, ne := 0, 0
	f.after(func(c herdrCall) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case c.Method == "agent.prompt":
			np++
			if slices.Contains(lands, np) {
				appendTranscript(t, home, cwd, sidA, promptLine(cwd, str(c.Params["text"]), 0))
			}
			if s := guideAt(np); s != "" {
				f.setScreens("w1:p1", s, s)
			}
		case isKeys("esc")(c):
			ne++
			f.setScreens("w1:p1", empty, emptyANSI)
		}
	})
	return func() int { mu.Lock(); defer mu.Unlock(); return np },
		func() int { mu.Lock(); defer mu.Unlock(); return ne }
}

func guideNode(t *testing.T, transcript bool) (*Node, *fakeHerdr, string, string) {
	t.Helper()
	withSubmitGrace(t, 50*time.Millisecond)
	old := noticeSettle
	noticeSettle = 0
	t.Cleanup(func() { noticeSettle = old })
	n, f, home := herdrNode(t)
	cwd := mkdir(t, filepath.Join(home, "proj"))
	seedAgents(t, n, f, claudeAgent(sidA, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, ""))
	if transcript { // an earlier turn: the file is there, without the message being sent
		writeTranscript(t, home, cwd, sidA, time.Now().Add(-time.Hour),
			`{"type":"user","timestamp":"2026-01-01T00:00:00Z","cwd":"`+cwd+`","message":{"role":"user","content":"earlier"}}`)
	}
	return n, f, home, cwd
}

// #5504: a dialog (Claude Code's auto mode setup guide) opened right as the message was submitted and took it. No key
// is pressed on it and nothing is typed again; the send fails with delivered "unknown" instead of answering success,
// whether or not there is a transcript to tell.
func TestSendADialogTookIsNotReportedDelivered(t *testing.T) {
	for _, transcript := range []bool{true, false} {
		t.Run(map[bool]string{true: "transcript", false: "no transcript"}[transcript], func(t *testing.T) {
			n, f, home, cwd := guideNode(t, transcript)
			teach := screenFixture(t, "claude-2.1.318-teach-auto-mode-184.txt")
			prompts, escs := guidePane(t, f, home, cwd, func(int) string { return teach })
			_, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "run the voice check"})
			if err == nil {
				t.Fatal("send answered success for a message the dialog took")
			}
			if _, data := refusalOf(t, err); data["delivered"] != deliveredUnknown {
				t.Fatalf("delivered %v: %v", data["delivered"], err)
			}
			if prompts() != 1 || escs() != 0 {
				t.Fatalf("prompts %d, esc %d; want 1 and 0", prompts(), escs())
			}
			for _, c := range f.calls() {
				if isKeys("enter")(c) {
					t.Fatalf("pressed Enter on the dialog: %v", c)
				}
			}
		})
	}
}

// A send with no dialog is as before: one prompt, no Esc, success.
func TestSendWithoutADialogIsUnchanged(t *testing.T) {
	n, f, home, cwd := guideNode(t, true)
	prompts, escs := guidePane(t, f, home, cwd, func(int) string { return "" }, 1)
	if _, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "run the voice check"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if prompts() != 1 || escs() != 0 {
		t.Fatalf("prompts %d, esc %d; want 1 and 0", prompts(), escs())
	}
}

// The dialog came up after the message went in (the transcript has it): the send succeeds, and the dialog is left
// alone.
func TestSendLeavesADialogAfterTheMessageWentIn(t *testing.T) {
	n, f, home, cwd := guideNode(t, true)
	teach := screenFixture(t, "claude-2.1.318-teach-auto-mode-184.txt")
	prompts, escs := guidePane(t, f, home, cwd, func(int) string { return teach }, 1)
	if _, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "run the voice check"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if prompts() != 1 || escs() != 0 {
		t.Fatalf("prompts %d, esc %d; want 1 and 0", prompts(), escs())
	}
}
