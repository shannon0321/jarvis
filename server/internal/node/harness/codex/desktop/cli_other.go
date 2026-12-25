//go:build !windows

package desktop

import (
	"os"
	"runtime"
)

const bundledPath = "/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin/codex"

func BundledCLI() string {
	if runtime.GOOS == "darwin" {
		if info, err := os.Stat(bundledPath); err == nil && info.Mode().IsRegular() {
			return bundledPath
		}
	}
	return ""
}

// ExecutableCLI uses the bundled binary only when it is executable.
func ExecutableCLI() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	if st, err := os.Stat(bundledPath); err == nil && !st.IsDir() && st.Mode().Perm()&0o111 != 0 {
		return bundledPath
	}
	return ""
}
