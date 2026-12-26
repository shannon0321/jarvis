package machine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

var errStorageOutsideRoot = errors.New("path is outside allowed root")

type storageDirTarget struct {
	categoryID      string
	targetID        string
	roots           []string // allowed parent roots for guard check
	paths           []string // one or more target directories
	users           []string // toolchain executables that mark the cache in_use
	action          string
	rotatedLogsOnly bool // preserve active/current & open log files; only reclaim rotated/archived logs
}

func storageDirTargets(deps storageDeps) []storageDirTarget {
	home := deps.home
	dataDir := deps.dataDir
	env := deps.getenv
	cacheBase := storageUserCacheDir(deps.goos, home, env)

	goBuild := env("GOCACHE")
	if goBuild == "" && cacheBase != "" {
		goBuild = filepath.Join(cacheBase, "go-build")
	}
	goMod := env("GOMODCACHE")
	if goMod == "" {
		if gopath := env("GOPATH"); gopath != "" {
			goMod = filepath.Join(filepath.SplitList(gopath)[0], "pkg", "mod")
		} else if home != "" {
			goMod = filepath.Join(home, "go", "pkg", "mod")
		}
	}
	npmCache := resolveNpmCacheDir(home, env("npm_config_cache"))
	pipCache := env("PIP_CACHE_DIR")
	if pipCache == "" && cacheBase != "" {
		pipCache = filepath.Join(cacheBase, "pip")
	}

	var logPaths, backupPaths []string
	var personaRoots []string
	if dataDir != "" {
		personaRoots = append(personaRoots, dataDir)
		logPaths = append(logPaths, filepath.Join(dataDir, "log"), filepath.Join(dataDir, "logs"))
		backupPaths = append(backupPaths,
			filepath.Join(dataDir, "backups"),
			filepath.Join(dataDir, "update", "development-backups"),
		)
	}
	if home != "" {
		personaRoots = append(personaRoots, home)
	}

	homeRoots := []string{}
	if home != "" {
		homeRoots = append(homeRoots, home)
	}

	return []storageDirTarget{
		{
			categoryID: proto.StorageCategoryGoBuild,
			targetID:   proto.StorageTargetGoBuild,
			roots:      homeRoots,
			paths:      nonEmptyPaths(goBuild),
			users:      []string{"go", "gopls", "compile"},
			action:     "empty_dir_contents",
		},
		{
			categoryID: proto.StorageCategoryGoMod,
			targetID:   proto.StorageTargetGoMod,
			roots:      homeRoots,
			paths:      nonEmptyPaths(goMod),
			users:      []string{"go", "gopls"},
			action:     "empty_dir_contents",
		},
		{
			categoryID: proto.StorageCategoryNpmCache,
			targetID:   proto.StorageTargetNpmCache,
			roots:      homeRoots,
			paths:      nonEmptyPaths(npmCache),
			users:      []string{"npm", "npx"},
			action:     "empty_dir_contents",
		},
		{
			categoryID: proto.StorageCategoryPipCache,
			targetID:   proto.StorageTargetPipCache,
			roots:      homeRoots,
			paths:      nonEmptyPaths(pipCache),
			users:      []string{"pip", "python"},
			action:     "empty_dir_contents",
		},
		{
			categoryID:      proto.StorageCategoryPersonaLogs,
			targetID:        proto.StorageTargetPersonaLogs,
			roots:           personaRoots,
			paths:           logPaths,
			action:          "remove_rotated_logs",
			rotatedLogsOnly: true,
		},
		{
			categoryID: proto.StorageCategoryPersonaBackups,
			targetID:   proto.StorageTargetPersonaBackups,
			roots:      personaRoots,
			paths:      backupPaths,
			action:     "empty_dir_contents",
		},
	}
}

func resolveNpmCacheDir(home, envCache string) string {
	if v := strings.TrimSpace(envCache); v != "" {
		clean := filepath.Clean(v)
		if !filepath.IsAbs(clean) {
			return ""
		}
		if filepath.Base(clean) == "_cacache" {
			return clean
		}
		cacache := filepath.Join(clean, "_cacache")
		if _, err := os.Lstat(cacache); err == nil {
			// Return `_cacache` whenever it exists (even if symlink or non-directory) so
			// `guardStorageDir` accepts real directories and rejects symlinks/files instead
			// of widening cleanup to the parent directory.
			return cacache
		} else if !errors.Is(err, fs.ErrNotExist) {
			// Do not fall back to the parent directory on non-NotExist stat errors.
			return cacache
		}
		return clean
	}
	if home != "" {
		return filepath.Join(home, ".npm", "_cacache")
	}
	return ""
}

func nonEmptyPaths(paths ...string) []string {
	var out []string
	for _, p := range paths {
		if p != "" && filepath.IsAbs(p) {
			out = append(out, filepath.Clean(p))
		}
	}
	return out
}

func storageUserCacheDir(goos, home string, env func(string) string) string {
	if home == "" {
		return ""
	}
	if goos == "darwin" {
		return filepath.Join(home, "Library", "Caches")
	}
	if v := env("XDG_CACHE_HOME"); filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	return filepath.Join(home, ".cache")
}

func guardStorageDirAnyRoot(roots []string, p string) (string, error) {
	var notExistErr error
	var specificErr error
	for _, r := range roots {
		if r == "" {
			continue
		}
		real, err := guardStorageDir(r, p)
		if err == nil {
			return real, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			if notExistErr == nil {
				notExistErr = err
			}
			continue
		}
		if specificErr == nil || errors.Is(specificErr, errStorageOutsideRoot) {
			specificErr = err
		}
	}
	if notExistErr != nil {
		if specificErr != nil && !errors.Is(specificErr, errStorageOutsideRoot) {
			return "", specificErr
		}
		return "", notExistErr
	}
	if specificErr != nil {
		return "", specificErr
	}
	return "", errStorageOutsideRoot
}

// guardStorageDir resolves p and ensures it is a real directory strictly inside root with no symlink traversal.
func guardStorageDir(root, p string) (string, error) {
	if root == "" || p == "" || !filepath.IsAbs(root) || !filepath.IsAbs(p) {
		return "", errStorageOutsideRoot
	}
	rel, ok := storageInsideRoot(root, p)
	if !ok {
		return "", errStorageOutsideRoot
	}
	info, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return "", errStorageOutsideRoot
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	realPath, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	if realPath != filepath.Join(realRoot, rel) {
		return "", errStorageOutsideRoot
	}
	if _, ok := storageInsideRoot(realRoot, realPath); !ok {
		return "", errStorageOutsideRoot
	}
	return realPath, nil
}

func storageInsideRoot(root, p string) (string, bool) {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func storageTilde(home, p string) string {
	if home == "" || p == "" {
		return p
	}
	if rel, ok := storageInsideRoot(home, p); ok {
		return "~/" + filepath.ToSlash(rel)
	}
	if filepath.Clean(p) == filepath.Clean(home) {
		return "~"
	}
	return p
}

func sanitizeStorageErr(home string, err error) string {
	if err == nil {
		return ""
	}
	if home == "" {
		return err.Error()
	}
	return strings.ReplaceAll(err.Error(), filepath.Clean(home), "~")
}
