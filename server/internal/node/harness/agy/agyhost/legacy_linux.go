package agyhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// legacyUnit is the user service an earlier node ran a host in.
func legacyUnit(root, id string) string {
	scope := sha256.Sum256([]byte(filepath.Clean(root)))
	return "persona-agy-ls-" + hex.EncodeToString(scope[:6]) + "-" + id + ".service"
}

func stopLegacyHost(ctx context.Context, root, id, _ string) error {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "stop", legacyUnit(root, id)).CombinedOutput()
	var exit *exec.ExitError
	// Exit status 5: the unit is not loaded, so nothing is running.
	if err == nil || errors.As(err, &exit) && exit.ExitCode() == 5 {
		return nil
	}
	return fmt.Errorf("stop Antigravity language server %s: %w: %s", id, err, strings.TrimSpace(string(out)))
}
