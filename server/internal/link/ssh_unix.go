//go:build unix

package link

import (
	"syscall"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

func sshProcAttr() *syscall.SysProcAttr {
	return osproc.SessionGroupAttr()
}
