package prompts

import (
	"strings"
	"testing"
)

// A task whose Agent runs `personad tty-exec` tells its supervisor where the user types (assistant/terminalwait): the
// terminal's name, the prompt's fixed label and the link, never an input, and never a request to pass one on in chat.
func TestASupervisionEntryPointsAtTheTerminalWaitingForTheUser(t *testing.T) {
	t.Parallel()
	entry := SuperviseEntry{ID: "todo_tty", Title: "Ship the release", Kind: "worker_input", Session: "s1", Machine: "box",
		Said: "The VPN login needs the one-time code.",
		Terminals: []SuperviseTerminal{{Title: "Sign in to the VPN", Hint: "Verification code:", Machine: "Example laptop", Session: "s1",
			Waiting: true, URL: "https://hub.example.com/s/box/s1?view=term"}}}
	main := RenderSupervise(Supervise{Entries: []SuperviseEntry{entry}})
	leader := RenderWorkerSupervise([]SuperviseEntry{entry})
	for who, out := range map[string]string{"main": main, "leader": leader} {
		for _, want := range []string{"Terminal waiting for the user on Example laptop: Sign in to the VPN (Verification code:), prompting now",
			"Only the user types into it", "https://hub.example.com/s/box/s1?view=term"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s's message lacks %q:\n%s", who, want, out)
			}
		}
	}
	if !strings.Contains(main, "never ask for the input in chat") || !strings.Contains(main, "Open terminal button") {
		t.Errorf("main's message does not say how the user types:\n%s", main)
	}
	if !strings.Contains(leader, "Never ask anyone for that input in a message") {
		t.Errorf("the leader's message does not forbid asking for the input:\n%s", leader)
	}

	// a command not prompting yet, with no label and no name for its computer
	quiet := entry
	quiet.Terminals = []SuperviseTerminal{{Title: "sudo", URL: "/s/box/s1?view=term"}}
	if out := RenderSupervise(Supervise{Entries: []SuperviseEntry{quiet}}); !strings.Contains(out, "Terminal waiting for the user: sudo. Only the user") ||
		strings.Contains(out, "prompting now") {
		t.Errorf("a quiet terminal:\n%s", out)
	}

	none := entry
	none.Terminals = nil
	for _, out := range []string{RenderSupervise(Supervise{Entries: []SuperviseEntry{none}}), RenderWorkerSupervise([]SuperviseEntry{none})} {
		if strings.Contains(out, "Terminal waiting") || strings.Contains(out, "?view=term") {
			t.Errorf("a task with no terminal mentions one:\n%s", out)
		}
	}
}
