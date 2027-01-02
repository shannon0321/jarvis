package agyhost

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type bindMount struct {
	source, target string
	flags          uintptr
}

// profileMounts gives the server its own data directory at the path the CLI
// reads. The shared one stays reachable inside the namespace first, for the
// private directory's links to the conversations (sharedData).
func profileMounts(dir string, spec launchSpec) []bindMount {
	return []bindMount{
		{filepath.Join(dir, "mcp_config.json"), mcpConfig(spec.Home), unix.MS_BIND},
		{spec.Data, sharedMount(dir), unix.MS_BIND | unix.MS_REC},
		{privateData(dir), nativeData(spec.Home), unix.MS_BIND},
	}
}

func execArgs(dir string, spec launchSpec, args []string) ([]string, error) {
	for _, mount := range profileMounts(dir, spec) {
		if err := unix.Mount(mount.source, mount.target, "", mount.flags, ""); err != nil {
			return nil, fmt.Errorf("bind Antigravity profile at %s: %w", mount.target, err)
		}
	}
	// Best-effort bind mount for isolated per-launcher admin_settings.json (e.g. models.list[].maxOutputTokens).
	if len(spec.AdminSettings) > 0 {
		const target = "/etc/antigravity/admin_settings.json"
		if info, err := os.Stat(target); err == nil && info.Mode().IsRegular() {
			if err := unix.Mount(filepath.Join(dir, "admin_settings.json"), target, "", unix.MS_BIND, ""); err != nil {
				fmt.Fprintf(os.Stderr, "bind Antigravity admin settings at %s: %v\n", target, err)
			}
		}
	}
	// A skill folder that cannot be hidden stays: the server starts with the user's skills rather than not at all.
	for _, target := range spec.Mask {
		if err := unix.Mount(emptySkills(dir), target, "", unix.MS_BIND, ""); err != nil {
			fmt.Fprintf(os.Stderr, "hide skill folder %s: %v\n", target, err)
		}
	}
	setpriv, err := exec.LookPath("setpriv")
	if err != nil {
		return nil, err
	}
	return append([]string{setpriv, "--bounding-set=-all", "--inh-caps=-all", "--ambient-caps=-all", "--no-new-privs", "--"}, args...), nil
}

// startArgs keeps the owner's UID for the CLI and its shell subprocesses. The
// host uses capabilities inside its own namespace for the profile mounts, then
// execArgs drops them before running the CLI.
func startArgs(dir, program string) []string {
	return []string{"unshare", "--user", "--map-current-user", "--keep-caps", "--mount", "--propagation", "private",
		"--", program, "node-agy-host", dir}
}
