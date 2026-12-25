//go:build !windows

package node

import "os/exec"

func prepareDesktopChild(cmd *exec.Cmd) {}
