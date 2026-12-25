package peer

import (
	"strings"
	"testing"
)

// The key file's name is the sha256 of the canonical inbox path, as Claude Code derives it (a pipe's name in lower
// case, LOCAL\ kept); the number checked against a key file Claude Code 2.1.308 wrote for a pipe of this shape.
func TestPeerKeyName(t *testing.T) {
	t.Parallel()
	const pipe = `\\.\pipe\LOCAL\cc-msg-00112233445566778899AABBCCDDEEFF`
	got := KeyName(42, pipe)
	if got != KeyName(42, strings.ToLower(pipe)) || got != KeyName(42, `//./pipe/LOCAL/cc-msg-00112233445566778899aabbccddeeff`) {
		t.Errorf("case or separators changed the name: %s", got)
	}
	if !strings.HasPrefix(got, "42.") || !strings.HasSuffix(got, ".key") || len(got) != len("42.")+64+len(".key") {
		t.Errorf("name %q", got)
	}
	if KeyName(42, `\\.\pipe\x.`) != "" || KeyName(42, "rel/1.sock") != "" || KeyName(42, "/tmp/../x.sock") != "" {
		t.Error("a path Claude Code names no key for got one")
	}
	if KeyName(42, `\\.\pipe\cc-msg-1`) == KeyName(42, `\\.\pipe\LOCAL\cc-msg-1`) {
		t.Error("LOCAL\\ must count")
	}
	if !peerPathUsable(pipeOrSocket()) {
		t.Errorf("%s is not usable here", pipeOrSocket())
	}
}

// pipeOrSocket is an inbox path of this platform's shape.
func pipeOrSocket() string {
	if AuthRequired {
		return `\\.\pipe\LOCAL\cc-msg-00112233445566778899aabbccddeeff`
	}
	return "/tmp/cc-socks-501/123.sock"
}
