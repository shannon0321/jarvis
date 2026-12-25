package node

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
)

// claudeStreamUsage keeps a quota event or /usage report as its launcher's usage source, the way a local runtime's
// usage.windows report is kept (runtimeUsageWindows): nothing while collection is off, the newest sample wins, and the
// next snapshot keeps it like any quiet source. The sample names its launcher, so a wrapper around claude reads as itself.
func (n *Node) claudeStreamUsage(launcher, configDir string, line []byte, now time.Time) {
	a, ok := claude.UsageReport(launcher, line, now)
	if !ok {
		return
	}
	if configDir == "" || configDir == "default" {
		configDir = n.defaultClaudeDir()
	}
	n.recordUsageSample(claude.UsageSource(launcher, configDir), a, now)
}
