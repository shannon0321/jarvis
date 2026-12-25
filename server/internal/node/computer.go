package node

import (
	"context"
	"io"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// screenPort is where macOS's Screen Sharing (VNC) listens; the live screen reaches it through the hub's port relay.
const screenPort = 5900

// screenSharing: macOS's Screen Sharing answers on 127.0.0.1:5900.
func screenSharing(ctx context.Context) (sharing, cursor bool) {
	sharing = answersRFB(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(screenPort)))
	return sharing, sharing && runtime.GOOS == "darwin"
}

// answersRFB: what listens at addr greets with RFB's version ("RFB 003.889" from macOS).
func answersRFB(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	greeting := make([]byte, 4)
	_, err = io.ReadFull(c, greeting)
	return err == nil && string(greeting) == "RFB "
}

func plistString(ctx context.Context, plist, key string) string {
	out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", key, "raw", "-o", "-", plist).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
