package androidmcp

import (
	"bytes"
	"context"
	"crypto/sha512"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Regenerate the lock with npm install --package-lock-only --ignore-scripts --no-audit --no-fund --omit=dev.
// npm ci verifies the SHA-512 in the lock for every tarball. Record the installed tree after it succeeds.
//
//go:embed package.json package-lock.json
var packageFiles embed.FS

const (
	releaseDir = "1.0.24"
	entry      = "node_modules/@mobilenext/mobile-mcp/lib/index.js"
	receipt    = ".tree-sha512"
)

var (
	errIntegrity = errors.New("Android MCP cache failed integrity verification")
	errRuntime   = errors.New("Android MCP requires Node.js 22.12 or later")
)

func (d *Domain) nodePath(ctx context.Context) (string, error) {
	node, err := d.exec.LookPath("node")
	if err != nil {
		return "", errRuntime
	}
	out, err := d.exec.Output(ctx, Command{Path: node, Args: []string{"--version"}, Env: []string{"PATH=" + d.path}})
	if err != nil {
		return "", errRuntime
	}
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(string(out)), "v"), ".")
	if len(parts) != 3 {
		return "", errRuntime
	}
	major, _ := strconv.Atoi(parts[0])
	minor, _ := strconv.Atoi(parts[1])
	if major < 22 || major == 22 && minor < 12 {
		return "", errRuntime
	}
	return node, nil
}

func (d *Domain) hasInstaller() bool {
	if _, err := os.Stat(filepath.Join(d.cache, releaseDir, entry)); err == nil {
		return true
	}
	_, err := d.exec.LookPath("npm")
	return err == nil
}

// Start returns the native stdio pipes. The broker owns the connection after startup.
func (d *Domain) Start(ctx context.Context) (io.ReadWriteCloser, error) {
	adb, sdk, err := d.adbPath()
	if err != nil {
		return nil, errors.New("Android MCP requires adb")
	}
	node, err := d.nodePath(ctx)
	if err != nil {
		return nil, err
	}
	dir, err := d.installed(ctx, node)
	if err != nil {
		return nil, err
	}
	env := append(d.adbEnv(adb, sdk), "MOBILEMCP_LEGACY_ROBOT=1", "MOBILEMCP_DISABLE_TELEMETRY=1")
	return d.exec.Start(ctx, Command{Path: node, Args: []string{filepath.Join(dir, entry), "--stdio"}, Dir: dir, Env: env})
}

func (d *Domain) installed(ctx context.Context, node string) (string, error) {
	select {
	case d.install <- struct{}{}:
		defer func() { <-d.install }()
	case <-ctx.Done():
		return "", ctx.Err()
	}

	if err := os.MkdirAll(d.cache, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(d.cache)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errIntegrity
	}
	if info.Mode().Perm() != 0700 {
		if err := os.Chmod(d.cache, 0700); err != nil {
			return "", err
		}
	}

	dir := filepath.Join(d.cache, releaseDir)
	if _, err := os.Lstat(dir); err == nil {
		if err := verifyCache(dir); err != nil {
			return "", errors.Join(err, os.RemoveAll(dir))
		}
		return dir, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	npm, err := d.exec.LookPath("npm")
	if err != nil {
		return "", errors.New("Android MCP requires npm for installation")
	}
	stage, err := os.MkdirTemp(d.cache, ".install-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	for _, name := range []string{"package.json", "package-lock.json"} {
		data, err := packageFiles.ReadFile(name)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(stage, name), data, 0600); err != nil {
			return "", err
		}
	}

	cache := filepath.Join(stage, ".npm-cache")
	args := []string{"ci", "--ignore-scripts", "--no-audit", "--no-fund", "--omit=dev", "--no-bin-links", "--engine-strict",
		"--registry=https://registry.npmjs.org/", "--cache", cache, "--userconfig", filepath.Join(stage, ".npm-user"),
		"--globalconfig", filepath.Join(stage, ".npm-global")}
	env := []string{"HOME=" + stage, "PATH=" + filepath.Dir(node) + string(filepath.ListSeparator) + d.path}
	if _, err := d.exec.Output(ctx, Command{Path: npm, Args: args, Dir: stage, Env: env}); err != nil {
		return "", err
	}
	if err := os.RemoveAll(cache); err != nil {
		return "", err
	}
	sum, err := installedDigest(stage)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, receipt), []byte(sum), 0600); err != nil {
		return "", err
	}
	if err := os.Rename(stage, dir); err != nil {
		return "", err
	}
	return dir, nil
}

func verifyCache(dir string) error {
	sum, err := installedDigest(dir)
	if err != nil {
		return err
	}
	want, err := os.ReadFile(filepath.Join(dir, receipt))
	if err != nil || sum != string(want) {
		return errIntegrity
	}
	return nil
}

func installedDigest(dir string) (string, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return "", errIntegrity
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", errIntegrity
	}
	defer root.Close()
	for _, name := range []string{"package.json", "package-lock.json"} {
		data, err := root.ReadFile(name)
		embedded, _ := packageFiles.ReadFile(name)
		if err != nil || !bytes.Equal(data, embedded) {
			return "", errIntegrity
		}
	}
	if info, err := root.Stat(entry); err != nil || !info.Mode().IsRegular() {
		return "", errIntegrity
	}
	h := sha512.New()
	err = fs.WalkDir(root.FS(), "node_modules", func(path string, item fs.DirEntry, err error) error {
		if err != nil || item.IsDir() {
			return err
		}
		if !item.Type().IsRegular() {
			return errIntegrity
		}
		f, err := root.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", path, info.Size())
		_, err = io.Copy(h, f)
		return err
	})
	if err != nil {
		return "", errors.Join(errIntegrity, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
