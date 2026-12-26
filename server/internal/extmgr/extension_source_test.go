package extmgr

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/extension/denohost"
	"github.com/shannon0321/jarvis/server/internal/extension/host"
)

// requireSourceBuildBun is the bun that builds extension sources and fixtures; a test that needs one skips without it.
func requireSourceBuildBun(t *testing.T) string {
	t.Helper()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun not in PATH")
	}
	return bun
}

func TestSourceHasNoOptOutOrUnconfiguredFallback(t *testing.T) {
	ps := &extensions{h: &Manager{cfg: &Config{}}}
	ps.sandboxes.noDefault = true
	p := &extension.Extension{Manifest: &extension.Manifest{Runtime: &extension.Runtime{Mode: extension.RuntimeDeno}}, Record: extension.Record{ID: "example", Source: extension.SourceInstalled}}
	if err := ps.sourceSpec(context.Background(), p, &host.Spec{}); err == nil {
		t.Fatal("missing pin accepted")
	}
	if err := ps.confineSource(context.Background(), p, &host.Spec{}); err == nil {
		t.Fatal("test noDefault caused source fallback")
	}
	off := false
	if err := ps.setSandbox(context.Background(), p, &off, "test"); err == nil {
		t.Fatal("owner opt-out accepted")
	}
	ps.h.cfg.ExtensionRuntime = &denohost.Config{}
	for _, granted := range []extension.Permissions{{HubAPI: true}, {AgentRuntimes: true}} {
		p.Record.Granted = granted
		if err := ps.sourceSpec(context.Background(), p, &host.Spec{}); err == nil || !strings.Contains(err.Error(), "scoped hub grants") {
			t.Fatal("inherited unrestricted/native grant reached the runtime", err)
		}
	}
}
