package devices

import "github.com/shannon0321/jarvis/server/internal/osproc"

func proxyProcessAlive(pid int) bool {
	return osproc.Alive(pid)
}

func killProxyProcess(pid int) {
	_ = osproc.Kill(pid)
}
