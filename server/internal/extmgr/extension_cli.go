package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/shannon0321/jarvis/server/internal/extmgr/extcli"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
)

// ExtensionCommand runs `personad extension <args>`.
func ExtensionCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return extcli.Run(ctx, args, stdin, stdout, stderr, extcli.Hooks{
		Connect: localCLIHub,
		Auth: func(ctx context.Context, c *extcli.Client, args []string, stdin io.Reader, stdout io.Writer) error {
			return extensionAuthCommand(ctx, &extensionClient{c}, args, stdin, stdout)
		},
		Audit: func(ctx context.Context, c *extcli.Client, args []string, stdout io.Writer) error {
			return auditCommand(ctx, &extensionClient{c}, args, stdout)
		},
		NewDetail: func() any { return new(ExtensionDetail) },
		UpgradeConsentText: func(l i18n.Lang, up extcli.UpgradeConsent) string {
			return upgradeConsentText(l, ExtensionUpgrade{RenameFrom: up.RenameFrom, RenameTo: up.RenameTo,
				Detail: up.Detail, AddedPermissions: up.AddedPermissions})
		},
	})
}

type extensionClient struct{ *extcli.Client }

func (c *extensionClient) l() i18n.Lang { return c.Lang() }
func (c *extensionClient) do(ctx context.Context, method, path string, body, out any) error {
	return c.Do(ctx, method, path, body, out)
}

// localCLIHub is hub.json on this machine (the token, the port).
func localCLIHub(l i18n.Lang) (*extcli.Client, error) {
	dir := identity.HomeDir()
	cfg := &Config{Listen: ":18660", dir: dir}
	b, err := os.ReadFile(dir + "/hub.json")
	if err != nil {
		return nil, errors.New(i18n.T(l, "extmgr-cli.no_hub_config", i18n.Args{"dir": dir}))
	}
	if err := json.Unmarshal(b, cfg); err != nil {
		return nil, err
	}
	if v := identity.Getenv("PERSONA_LISTEN"); v != "" {
		cfg.Listen = v
	}
	return extcli.NewClient(cfg.Listen, cfg.Token, l), nil
}
