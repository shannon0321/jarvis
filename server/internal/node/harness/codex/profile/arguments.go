package profile

import (
	"os"
	"path/filepath"
	"strings"
)

// codexConfigFlags are the flags that make a 0.163 Codex run its thread in its own process instead of on the shared
// daemon (codex-rs tui daemon_startup.rs).
var codexConfigFlags = []string{"-c", "--config", "-p", "--profile", "--enable", "--disable", "--oss", "--strict-config", "--no-daemon"}

// codexOwnProcess names the launcher flag that keeps a Codex off the shared app-server, "" for none (and for a
// launcher on an app-server of its own, --remote, whatever else it says).
func OwnProcess(argv []string) string {
	if OnRemote(argv) {
		return ""
	}
	for _, w := range argv {
		flag, _, _ := strings.Cut(w, "=")
		for _, f := range codexConfigFlags {
			if flag == f {
				return f
			}
		}
	}
	return ""
}

// codexOnRemote: the launcher attaches to an app-server of its own (--remote).
func OnRemote(argv []string) bool {
	for _, w := range argv {
		if w == "--remote" || strings.HasPrefix(w, "--remote=") {
			return true
		}
	}
	return false
}

// codexValueFlags are Codex's options that take the next argument as their value, so that value is no option itself.
var codexValueFlags = map[string]bool{"-m": true, "--model": true, "-c": true, "--config": true, "-p": true, "--profile": true,
	"-s": true, "--sandbox": true, "-a": true, "--ask-for-approval": true, "-C": true, "--cd": true, "-i": true, "--image": true,
	"--enable": true, "--disable": true, "--add-dir": true, "--local-provider": true, "--output-schema": true, "--color": true,
	"-o": true, "--output-last-message": true}

// codexChoosesProvider: Codex's options in args pick a model provider or profile themselves (-c model_provider=…, in
// any spelling, -p / --profile, --oss). Options end at "--": what follows is the prompt, whatever it says.
func ChoosesProvider(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return false
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		flag, val, attached := a, "", false
		if strings.HasPrefix(a, "--") {
			flag, val, attached = strings.Cut(a, "=")
		} else if len(a) > 2 { // -cKEY=V, -pNAME: a short option with its value attached
			flag, val, attached = a[:2], a[2:], true
		}
		if !attached && FlagTakesValue(flag) && i+1 < len(args) {
			i++
			val = args[i]
		}
		key, _, _ := strings.Cut(val, "=")
		switch {
		case flag == "--oss", flag == "-p", flag == "--profile":
			return true
		case (flag == "-c" || flag == "--config") && strings.TrimSpace(key) == "model_provider":
			return true
		}
	}
	return false
}

// codexRootMarker: dir has Codex's default project marker, a .git directory holding HEAD or a .git file (a linked
// worktree or a submodule).
func IsProjectRoot(dir string) bool {
	git := filepath.Join(dir, ".git")
	st, err := os.Stat(git)
	if err != nil {
		return false
	}
	if !st.IsDir() {
		return true
	}
	_, err = os.Stat(filepath.Join(git, "HEAD"))
	return err == nil
}

// FlagTakesValue reports whether a following token is a native option value.
func FlagTakesValue(flag string) bool { return codexValueFlags[flag] }
