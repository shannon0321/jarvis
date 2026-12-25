//go:build !windows

package sqlitecli

import "os/exec"

func fallbackDirs() []string { return nil }

func hideWindow(*exec.Cmd) {}
