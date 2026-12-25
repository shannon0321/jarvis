package backup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/dbpath"
	"github.com/shannon0321/jarvis/server/internal/identity"
)

// Discover resolves the local Hub and built-in Manager files.
func Discover(opts Options) (Target, Target, error) {
	var config struct {
		DatabaseDir string `json:"database_dir"`
		Assistant   struct {
			External bool `json:"external"`
		} `json:"assistant"`
	}
	data, err := os.ReadFile(filepath.Join(opts.Home, "hub.json"))
	if errors.Is(err, os.ErrNotExist) && opts.BundleHome != "" {
		data, err = os.ReadFile(filepath.Join(opts.BundleHome, "runtime", "hub.json"))
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Target{}, Target{}, err
	}
	if err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return Target{}, Target{}, errors.New("invalid Hub backup configuration")
		}
	}
	if config.Assistant.External {
		return Target{}, Target{}, errors.New("an externally hosted built-in manager is outside this backup's scope")
	}
	dir := opts.DatabaseDir
	if dir == "" {
		dir = identity.Getenv(dbpath.DirEnv)
	}
	if dir == "" {
		dir = config.DatabaseDir
	}
	if dir != "" && !filepath.IsAbs(dir) {
		return Target{}, Target{}, errors.New("database directory must be absolute")
	}
	dir, err = filepath.Abs(filepath.Dir(dbpath.Path(opts.Home, dir, dbpath.Hub)))
	if err != nil {
		return Target{}, Target{}, err
	}
	return Target{Part: "hub", URL: dir, Database: dbpath.Hub},
		Target{Part: "manager", URL: dir, Database: dbpath.Manager}, nil
}
