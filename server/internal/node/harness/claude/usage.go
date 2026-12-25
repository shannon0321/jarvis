package claude

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// usageWindows hands the subscription windows of a reply's quota event or /usage report to the node as a runtime's usage.windows
// report (AGENTS/integrations/runtimes.md "Runtime subscription usage windows"), naming the session's launcher. Claude
// Code measured them on the requests it already made, through whatever network path the launcher gave it (a wrapper's
// own proxy included), so the sidebar's bars cost no request, credential or process of Persona's: the companion only
// passes on what the stream says. An event without windows (an API key, a gateway) reports nothing.
func (d *decoder) usageWindows(launcher string, line []byte) {
	a, ok := transcript.ClaudeRateLimitAccount(line, d.cfg.Clock.Now())
	if !ok {
		return
	}
	a.Launchers = []string{cmp.Or(launcher, "claude")}
	_ = d.peer.Notify("usage.windows", a)
}
