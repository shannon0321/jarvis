package assistant

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// A manager made in the app is the same program as the assistant the hub starts, with
// a directory of its own: manager.json there says who it is and where the hub is, and everything it keeps on disk (the
// knowledge base, secret.key, extensions and SQLite database) is under it.

const ManagerFile = managerconf.ManagerFile

type ManagerConfig = managerconf.ManagerConfig

var (
	DefaultManagerDir    = managerconf.DefaultManagerDir
	ReadManagerConfig    = managerconf.ReadManagerConfig
	WriteManagerConfig   = managerconf.WriteManagerConfig
	WriteManagerConfigTo = managerconf.WriteManagerConfigTo
)

// RunManager is `personad manager run`: the manager whose manager.json is in dir, until ctx ends. Its data
// directory is dir (PERSONA_HOME too, for what it starts). When the hub refuses its
// token (removed in the app, or installed again elsewhere) it says so once and returns bus.ErrRevoked, not trying
// again with it.
func RunManager(ctx context.Context, build update.Build, dir string) error {
	logger := log.New(os.Stderr, "manager: ", log.LstdFlags)
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	c, err := ReadManagerConfig(dir)
	if err != nil {
		return err
	}
	// Its sections of the configuration are in its manager.json, beside who it is; a hub.json of its directory (an
	// older build read the sections there) moves in once. One that does not read stops it before it opens its
	// database (its service starts it again, and it says why again).
	file := filepath.Join(dir, ManagerFile)
	ext, err := moveConfig(dir, file, nil, logger.Printf)
	if err != nil {
		return err
	}
	path, err := c.LocalDatabasePath(dir)
	if err != nil {
		return err
	}
	// What it starts (extensions, tools) finds its data directory, not the hub's.
	_ = identity.Setenv("PERSONA_HOME", dir)
	deploy := identity.Getenv("PERSONA_ASSISTANT_DEPLOY")
	if deploy == "" {
		deploy = "external"
		if _, err := os.Stat("/.dockerenv"); err == nil {
			deploy = "docker"
		}
	}
	return run(ctx, build, runOptions{ID: c.ID, Hub: c.Hub, Token: c.Token, Fingerprint: c.Fingerprint, Deploy: deploy,
		Dir: dir, ConfigFile: file, ExtConfig: ext, DatabasePath: path, StopWhenRevoked: true, Logf: logger.Printf})
}

// pinnedHTTPClient dials the hub only when its TLS key is fp's.
func pinnedHTTPClient(fp string) *http.Client { return link.Pinned(fp) }
