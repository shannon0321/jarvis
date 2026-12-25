package agy

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
)

// FindExecutable locates agy for a node started without a login shell.
// Prefer PATH and the user's wrapper so configured network routing is kept.
func FindExecutable(home string, systemDirs []string) string {
	name := "agy"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	candidates := []string{
		filepath.Join(home, ".local", "bin", name),
		filepath.Join(home, ".local", "share", "antigravity-cli", "bin", name),
	}
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			candidates = append(candidates, filepath.Join(localAppData, "agy", "bin", name))
		}
		candidates = append(candidates, filepath.Join(home, "AppData", "Local", "agy", "bin", name))
	}
	for _, dir := range systemDirs {
		candidates = append(candidates, filepath.Join(dir, name))
	}
	candidates = append(candidates, filepath.Join(home, ".volta", "bin", name))
	nvm, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", name))
	slices.Sort(nvm)
	slices.Reverse(nvm)
	for _, candidate := range append(candidates, nvm...) {
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && (info.Mode().Perm()&0o111 != 0 || runtime.GOOS == "windows") {
			return candidate
		}
	}
	return ""
}
