package node

import (
	"context"
	"os"
	"os/exec"
	"time"

	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// codexCatalogWait bounds discovery within one launcher.env request.
var codexCatalogWait = 2 * time.Second

func newCodexDiscovery(now func() time.Time) *codexprofile.Discovery {
	return codexprofile.NewDiscovery(now, func() (string, error) { return agentExecutable("codex") },
		func(ctx context.Context, exe string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, exe, "--version")
			killGroupOnCancel(cmd)
			return cmd.Output()
		})
}

var codexDiscovery = newCodexDiscovery(time.Now)

func codexCatalogInputOf(l proto.ManagedLauncher) (codexprofile.CatalogInput, bool) {
	if l.AgentType() != "codex" || codexprofile.ChoosesProvider(l.Args) {
		return codexprofile.CatalogInput{}, false
	}
	return codexprofile.NewCatalogInput(l.Name, managedEnv(l), os.Environ())
}

// codexCatalogFor looks for gateway metadata within the requesting launch's time budget.
func (n *Node) codexCatalogFor(l proto.ManagedLauncher) (catalog, codex string) {
	in, ok := codexCatalogInputOf(l)
	if !ok {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), codexCatalogWait)
	defer cancel()
	return codexDiscovery.Catalog(ctx, in, n.logf)
}

func codexVersionAt(ctx context.Context, exe string) string {
	return codexDiscovery.VersionAt(ctx, exe)
}

// sameFile: paths a and b name one file (a link and its target too); false when either is empty or missing.
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}
