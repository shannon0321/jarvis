package claude

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// UsageSource is the usage source of the Claude conversations one launcher runs with one config directory
// choice (modelExecution.ConfigDir): their newer report replaces their own older one and never another pair's, which
// may be signed in to another account.
func UsageSource(launcher, configDir string) string {
	if configDir != "" && configDir != "default" {
		configDir = pathutil.Real(configDir)
	}
	if launcher == "" {
		launcher = "claude"
	}
	return "claude-stream:" + harness.ShortHash(launcher+"\x00"+configDir)
}

// UsageReport projects a native frame without changing collection state.
func UsageReport(launcher string, line []byte, now time.Time) (proto.UsageAccount, bool) {
	account, ok := transcript.ClaudeRateLimitAccount(line, now)
	if !ok {
		return account, false
	}
	if launcher == "" || launcher == "." || launcher == "/" {
		launcher = "claude"
	}
	account.Launchers = []string{launcher}
	return account, true
}
