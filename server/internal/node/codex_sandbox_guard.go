package node

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/i18n"

	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"
)

func guardCodexWritableSymlinks(ctx context.Context, argv, env []string, cwd, home string) error {
	if name := codexprofile.IncompatibleWritableSymlink(argv, env, cwd, home); name != "" {
		return refusal("codex_writable_symlink", i18n.T(i18n.From(ctx), "rpc-errors.codex_writable_symlink", i18n.Args{"name": name}), nil)
	}
	return nil
}
