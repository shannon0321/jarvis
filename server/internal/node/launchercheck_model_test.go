package node

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A check runs its launcher under the login shell, so any other word would run as a command. A wrapper hub.json names is
// the hub's to vouch for, and its driver is asked for it by name.
func TestLauncherCheckAsksOnlyForLaunchers(t *testing.T) {
	n, _ := testNode(t)
	withShellLaunchers(t, "claude")
	n.runtimes = newRuntimeRegistry()
	n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
	var asked []any
	switchRuntimeFixture(t, n, "claude", func(_ string, request map[string]any) (any, error) {
		asked = append(asked, request["launcher"])
		return proto.LauncherCheck{OK: true}, nil
	}).hello.Caps.Check = true
	for _, configured := range []bool{false, true} {
		asked = nil
		check, err := n.launcherCheckWith(t.Context(), "mischief", launcherCheckOpts{configured: configured, agentType: "claude"})
		if err != nil || check.OK != configured || strings.Contains(check.Error, "unknown launcher") == configured || (len(asked) == 1) != configured {
			t.Fatalf("configured %v: %+v, %v, asked %v", configured, check, err, asked)
		}
	}
}

// A shell probe that failed says nothing of an alias the node already knows runs Codex.
func TestAFailedProbeKeepsACodexAlias(t *testing.T) {
	withCodexLaunchers(t, map[string][]string{"cdx": {"codex", "--profile", "example"}})
	probeCache.Lock()
	oldAt, oldGot := probeCache.at, probeCache.got
	probeCache.at = map[string]time.Time{"cdx": time.Now()}
	probeCache.got = map[string]proto.LauncherDetail{"cdx": {Error: "the shell did not answer"}}
	probeCache.Unlock()
	t.Cleanup(func() {
		probeCache.Lock()
		probeCache.at, probeCache.got = oldAt, oldGot
		probeCache.Unlock()
	})
	if got := (&Node{}).launcherModelsAgent(t.Context(), "cdx", ""); got != "codex" {
		t.Fatalf("cdx runs %q, want codex", got)
	}
}
