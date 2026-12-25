package node

import (
	"slices"
	"strings"
	"testing"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// "default" must leave CLAUDE_CONFIG_DIR unset: Claude reads an empty value as a directory and a resume finds nothing.
func TestClaudeProcessEnvDefaultUnsetsConfigDir(t *testing.T) {
	n := &Node{}
	got := n.claudeProcessEnv([]string{"HOME=/h", "CLAUDE_CONFIG_DIR=/old"}, n.assistantConfigDir("claude", "default"))
	if slices.ContainsFunc(got, func(e string) bool { return strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") }) {
		t.Fatalf("default kept CLAUDE_CONFIG_DIR: %q", got)
	}
	if !slices.Contains(got, "HOME=/h") {
		t.Fatalf("default dropped other variables: %q", got)
	}
	got = n.claudeProcessEnv([]string{"HOME=/h"}, "/p")
	if !slices.Contains(got, "CLAUDE_CONFIG_DIR=/p") {
		t.Fatalf("a chosen directory is not set: %q", got)
	}
	useShellLauncherNames(t)
	start := "~/start"
	n.home = "/h"
	n.claudeStartDir.Store(&start)
	for setup, want := range map[string]string{claudeprofile.ShellSetup("", shellQuote): "unset CLAUDE_CONFIG_DIR; ",
		claudeprofile.ShellSetup("/p", shellQuote): "export CLAUDE_CONFIG_DIR=/p; ", "": "export CLAUDE_CONFIG_DIR=/h/start; "} {
		if got := n.launcherScript("claude", setup); got != want+shellcmd.Invocation("claude") {
			t.Fatalf("script for the profile %q: %q", setup, got)
		}
	}
	if got := n.launcherScript("work", ""); got != shellcmd.Invocation("work") {
		t.Fatalf("a launcher with a profile of its own takes the computer's: %q", got)
	}
}
