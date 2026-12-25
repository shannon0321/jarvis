package node

import (
	"context"
	"os/exec"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func readLarkCLI(ctx context.Context, cli *proto.LarkCLI, path string) ([]byte, error) {
	if cli == nil {
		cli = &proto.LarkCLI{}
	}
	bin := cli.Bin
	if bin == "" {
		bin = "lark-cli"
	}
	if !filepath.IsAbs(bin) {
		p, err := exec.LookPath(bin)
		if err != nil {
			return nil, err
		}
		bin = p
	}
	args := append(larkCLIProfile(cli), "api", "GET", path)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = larkCLIEnv(bin)
	return cmd.Output()
}
