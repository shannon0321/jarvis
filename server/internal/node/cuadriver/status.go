package cuadriver

import (
	"encoding/json"
	"strings"
)

// Version reads `cua-driver --version`: "cua-driver 0.38.0" → "0.38.0".
func Version(out string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if f := strings.Fields(line); len(f) > 0 {
		return f[len(f)-1]
	}
	return ""
}

// DaemonRunning reads `cua-driver status`: "Cua Driver daemon is running" (or "… is not running").
func DaemonRunning(out string) bool {
	return strings.Contains(out, "daemon is running")
}

// Permissions reads `cua-driver permissions status --json`: booleans when the daemon answered; without it
// (daemon_running false) neither can be told.
func Permissions(out string) (accessibility, screenRecording string) {
	var p map[string]json.RawMessage
	if json.Unmarshal([]byte(out), &p) != nil {
		return "unknown", "unknown"
	}
	grant := func(raw json.RawMessage) string {
		switch strings.TrimSpace(string(raw)) {
		case "true":
			return "granted"
		case "false":
			return "missing"
		}
		return "unknown"
	}
	return grant(p["accessibility"]), grant(p["screen_recording"])
}

// Ended: Cua Driver refused a call because its session had ended.
func Ended(err error) bool { return strings.Contains(err.Error(), "session has ended") }
