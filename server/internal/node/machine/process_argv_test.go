package machine

import (
	"encoding/binary"
	"strings"
	"testing"
)

func TestDarwinArgvDoesNotReadEnvironmentOrLoseBoundaries(t *testing.T) {
	args := []string{"/usr/bin/codex", "resume", "--remote", "unix:///tmp/a path.sock"}
	data := make([]byte, 4)
	binary.NativeEndian.PutUint32(data, uint32(len(args)))
	data = append(data, []byte("/usr/bin/codex\x00\x00")...)
	data = append(data, []byte(strings.Join(args, "\x00")+"\x00SECRET=synthetic\x00")...)
	got, err := darwinArgv(data)
	if err != nil || strings.Join(got, "|") != strings.Join(args, "|") {
		t.Fatalf("kernel argument boundaries lost: %+v %v", got, err)
	}
	for _, bad := range [][]byte{nil, data[:3], data[:8], data[:len(data)-20]} {
		if _, err := darwinArgv(bad); err == nil {
			t.Fatal("truncated kernel arguments accepted")
		}
	}
}
