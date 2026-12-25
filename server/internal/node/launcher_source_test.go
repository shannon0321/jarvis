package node

import (
	"strings"
	"testing"
)

// What the rc files print as the login shell starts, or as it ends, is not a launcher's source.
func TestLauncherSourceLeavesOutTheShellsChatter(t *testing.T) {
	const greeting = "TEAM_TOKEN exported for example-service\nWelcome back\n"
	for name, tc := range map[string]struct{ out, want string }{
		"a program":  {greeting + launcherBegin + "codex is /opt/example/bin/codex\n" + launcherEnd + "bye\n", "codex is /opt/example/bin/codex"},
		"a function": {greeting + launcherBegin + "cc () {\n\tclaude --model example \"$@\"\n}\n" + launcherEnd, "cc () {\n\tclaude --model example \"$@\"\n}"},
		"nothing":    {greeting + launcherBegin + launcherEnd, ""},
		"no frame":   {greeting, ""},
	} {
		if got := launcherSource(tc.out); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	script := launcherSourceScript("cc")
	begin, end := strings.Index(script, "persona-launchers-begin"), strings.Index(script, "persona-launchers-end")
	if ask := strings.Index(script, "whence -f cc"); begin < 0 || ask < begin || end < strings.Index(script, "type cc") {
		t.Fatalf("the source is asked for outside the frame: %s", script)
	}
}
