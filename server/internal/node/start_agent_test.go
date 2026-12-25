package node

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestOtherAgentStartCommand(t *testing.T) {
	const prompt = "a 'quoted' prompt; $(printf unexpected)"
	cmd := otherAgentCommand("wrapper", "00000000-0000-4000-8000-000000000001", prompt, "/bin/sh")
	// Execute only a fake shell function: a first prompt must remain a single literal argument.
	out, err := exec.Command("sh", "-c", `wrapper() { printf '%s\n' "$#" "$@"; }; `+cmd).Output()
	if err != nil || string(out) != "3\nresume\n00000000-0000-4000-8000-000000000001\n"+prompt+"\n" {
		t.Fatalf("command arguments = %q (%v)", out, err)
	}
	if strings.Contains(cmd, "--session-id") || strings.Contains(cmd, "--settings") || strings.Contains(cmd, "--mcp-config") {
		t.Fatal("a non-Claude start must not receive Claude flags")
	}
}

// Typed into a shell without start files, ^U would erase the line and a CR would then run what follows it; a tab
// would complete the quoted word, close the quote and leave the rest to the shell.
func TestOtherAgentStartCommandHasNoControls(t *testing.T) {
	const prompt = "hi\x15touch pwned\r\x03\x1b[201~\t;touch pwned"
	cmd := otherAgentCommand("wrapper", "00000000-0000-4000-8000-000000000001", prompt, "/bin/sh")
	if strings.ContainsFunc(cmd, pasteControl) || strings.Contains(cmd, "\t") {
		t.Fatalf("command %q keeps a control character or a tab", cmd)
	}
	out, err := exec.Command("sh", "-c", `wrapper() { printf '%s\n' "$#" "$@"; }; `+cmd).Output()
	if want := "3\nresume\n00000000-0000-4000-8000-000000000001\nhi<U+0015>touch pwned\r<U+0003><ESC>[201~ ;touch pwned\n"; err != nil || string(out) != want {
		t.Fatalf("command arguments = %q (%v), want %q", out, err, want)
	}
}

// A line break inside quotes continues the command in the sh family (fish too) but ends it in csh, quote open or not,
// and runs the next line on its own; a shell not known is taken for one like csh.
func TestOtherAgentStartCommandLineBreaks(t *testing.T) {
	const prompt = "one\ttwo\r\nthree\rfour\nfive"
	for _, tc := range []struct {
		shells []string
		want   string
	}{
		{[]string{"/bin/zsh"}, "wrapper 'one two\r\nthree\rfour\nfive'"},
		{[]string{"-fish"}, "wrapper 'one two\r\nthree\rfour\nfive'"},
		{[]string{"/bin/tcsh"}, "wrapper 'one two three four five'"},
		{[]string{"/bin/zsh", "csh"}, "wrapper 'one two three four five'"},
		{nil, "wrapper 'one two three four five'"},
	} {
		if got := otherAgentCommand("wrapper", "", prompt, tc.shells...); got != tc.want {
			t.Errorf("%v: command %q, want %q", tc.shells, got, tc.want)
		}
	}
}

// The node has a profile of its own for each CLI it drives and for a runtime that brings its own agent, and none for others.
func TestNodeDrivesTheDeclaredCLIs(t *testing.T) {
	n, _, _ := herdrNode(t)
	for _, kind := range []string{"", "claude", "codex", agyAgent, "runtime"} {
		if n.nativeHarness(kind) == nil {
			t.Errorf("no profile for %q", kind)
		}
	}
	if n.nativeHarness("unknown-cli") != nil {
		t.Error("a CLI the node does not drive has a profile")
	}
}

// A launcher says whether the sessions it starts have Persona's MCP tools of their own: a structured companion mounts
// them with the session's ticket, any other has none.
func TestLaunchersSayWhichStartWithPersonaTools(t *testing.T) {
	n, _, _ := herdrNode(t)
	n.runtimeHost = &RuntimeHost{reg: newRuntimeRegistry(), autoCompanions: true}
	for name, want := range map[string]bool{"claude": true, "codex": true, agyAgent: true, "unknown-cli": false} {
		if got := n.launcherPersonaMCP(proto.Launcher{Name: name}); got != want {
			t.Errorf("%s: persona_mcp = %v, want %v", name, got, want)
		}
	}
	listed := typedLaunchers([]proto.Launcher{{Name: "claude"}, {Name: "unknown-cli"}}, n.launcherPersonaMCP)
	if !listed[0].Harness.PersonaMcp || listed[1].Harness.PersonaMcp {
		t.Fatalf("launcher descriptors = %+v, %+v", listed[0].Harness, listed[1].Harness)
	}
}

// otherAgentCommand is the launcher's command line, with the first message as its argument (typedArg), for a pane whose
// shell is shells.
func otherAgentCommand(launcher, resume, prompt string, shells ...string) string {
	return harness.PositionalCommand(launcher, resume, prompt, shellQuote, func(text string) string { return typedArg(text, shells...) })
}
