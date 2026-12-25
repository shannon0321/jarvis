package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestExplicitTeamDatabase(t *testing.T) {
	for _, raw := range []string{"", "relative.sqlite", "postgres://hidden@host/team"} {
		_, err := teamDatabase(raw)
		if err == nil || strings.Contains(err.Error(), "hidden") {
			t.Fatal("malformed or unspecified database should yield a generic error")
		}
	}
	path := filepath.Join(t.TempDir(), "team.sqlite")
	if got, err := teamDatabase(path); err != nil || got != path {
		t.Fatalf("an explicit team database should be accepted: %q, %v", got, err)
	}
}

func TestOnlyLiteralLoopback(t *testing.T) {
	for _, addr := range []string{":18082", "localhost:80", "192.0.2.10:8080", "[::]:8080"} {
		err := run([]string{"serve", "-listen", addr})
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("unexpected result for %q: %v", addr, err)
		}
	}
}
