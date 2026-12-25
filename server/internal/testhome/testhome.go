// Package testhome decides what a test binary may see of the machine it runs on: an empty home, a short temporary root
// whose path has no symlink in it, none of the coding CLIs, and none of the variables a live Persona, an agent session or
// a proxy exports. A plain `go test` and one through scripts/test/server_test_env.py then run the same tests on the same
// ground.
//
// The home keeps a test off the developer's real ~/.persona.
// Code that finds its state through the home directory (the assistant process a hub test starts, the hub's own
// setup) writes there when a test does not point PERSONA_HOME somewhere else. Run from a developer machine that has a
// hub on it, such a test rewrote the real hub's manager.json and secret.key, and the next run's assistant child read
// the poisoned file and never came up.
//
// A package whose tests start Persona processes, or reach the node's socket, calls Main from its TestMain: the tests
// run with HOME set to an empty directory and PERSONA_HOME (and its former name) unset, and the run fails if anything
// created <HOME>/.persona. A test that needs state sets PERSONA_HOME (t.Setenv) to a directory of its own.
//
// The temporary root is resolved because the product resolves the paths it keeps (a Codex home, a backup folder): on
// macOS $TMPDIR and /tmp are links into /private, and a fixture made under the link never equalled what the product
// said. A test of symlinks makes its own. It is short because a Unix socket's path is (ShortDir).
//
// Go tools a test starts (`go list` in the hub's architecture guard) still find the developer's Go env file, module
// cache and build cache: Main pins GOENV, GOPATH, GOMODCACHE and GOCACHE to what they were under the real HOME.
// Without that a child lost settings such as `go env -w GOPROXY=…`, fell back to the default proxy with an empty
// cache and timed out where that proxy is unreachable (#5191).
package testhome

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
)

// isolated names the throw-away home once Main made it: a test binary a test starts again inherits the variable and
// the HOME and PERSONA_HOME its parent's test set, and must not replace them.
const isolated = "PERSONA_TEST_HOME_ISOLATED"

// Active says whether this test binary runs through Main (or is started by one that does), for a test of a package's
// TestMain that needs no database.
func Active() bool { return os.Getenv(isolated) != "" }

// ChildEnv is the entry that keeps Main out of a test binary started again with an environment of the test's making.
func ChildEnv() string { return isolated + "=" + os.Getenv(isolated) }

// Main runs run (os.Exit(testhome.Main(m.Run)), or around dbtest.Main) with a throw-away HOME and returns its exit
// code, or 1 when the run left <HOME>/.persona behind.
func Main(run func() int) int { return runIn(run, os.Stderr) }

func runIn(run func() int, stderr io.Writer) int {
	if os.Getenv(isolated) != "" {
		return run()
	}
	root, err := os.MkdirTemp(shortRoot(), "pt-")
	if err != nil {
		fmt.Fprintf(stderr, "testhome: %v\n", err)
		return 1
	}
	defer os.RemoveAll(root)
	home, tmp := filepath.Join(root, "h"), filepath.Join(root, "t")
	for _, dir := range []string{home, tmp} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			fmt.Fprintf(stderr, "testhome: %v\n", err)
			return 1
		}
	}
	vars := map[string]string{"HOME": home, "USERPROFILE": home, isolated: home}
	if os.Getenv(live) == "" {
		if vars["PATH"], err = withoutPrograms(os.Getenv("PATH"), filepath.Join(root, "p")); err != nil {
			fmt.Fprintf(stderr, "testhome: %v\n", err)
			return 1
		}
	}
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		vars[k] = tmp
	}
	if os.Getenv("GOTMPDIR") != "" { // t.TempDir prefers it
		vars["GOTMPDIR"] = tmp
	}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); fromHost(name) {
			vars[name] = ""
		}
	}
	for k, v := range goEnv() { // read under the real HOME, before it changes
		vars[k] = v
	}
	restore := set(vars)
	defer restore()
	code := run()
	if left := leftBehind(home); len(left) > 0 {
		fmt.Fprintf(stderr, "testhome: the tests wrote to the default state directory ~/.persona (%d files, e.g. %s).\n"+
			"A test that needs state sets PERSONA_HOME to a directory of its own (t.Setenv).\n",
			len(left), strings.Join(left[:min(len(left), 5)], ", "))
		if code == 0 {
			code = 1
		}
	}
	return code
}

// programs are the coding CLIs that the product starts (harnesspolicy.Engine; server_test_env.py has the same list). No
// test finds the machine's own, nor a wrapper named after one (claude-…): it would run on the owner's account. A test
// gives itself a fake one. live leaves them where they are, for a live test that somebody asks for.
var programs = []string{"agy", "claude", "codex"}

const live = "PERSONA_LIVE_CLIS"

func isProgram(file fs.DirEntry) bool {
	name := strings.TrimSuffix(file.Name(), filepath.Ext(file.Name()))
	return slices.ContainsFunc(programs, func(p string) bool { return name == p || strings.HasPrefix(name, p+"-") })
}

// withoutPrograms is path without programs: each directory that holds one is replaced by links, made below dir, to
// everything else in it.
func withoutPrograms(path, dir string) (string, error) {
	entries := filepath.SplitList(path)
	for i, entry := range entries {
		files, _ := os.ReadDir(entry)
		if !slices.ContainsFunc(files, isProgram) {
			continue
		}
		entries[i] = filepath.Join(dir, strconv.Itoa(i))
		if err := os.MkdirAll(entries[i], 0o700); err != nil {
			return "", err
		}
		for _, file := range files {
			if isProgram(file) {
				continue
			}
			if err := os.Symlink(filepath.Join(entry, file.Name()), filepath.Join(entries[i], file.Name())); err != nil {
				return "", err
			}
		}
	}
	return strings.Join(entries, string(os.PathListSeparator)), nil
}

// hostNames and hostPrefixes are the variables of whatever started the test run: a live Persona, the agent session
// that typed the command, a service manager, a shell's profile, a proxy (which would carry a fixture's loopback calls
// away). A test that needs one sets it. A test's own switches (PERSONA_TEST_*, PERSONA_LIVE_*, ...) stay.
var (
	hostNames = []string{"PERSONA_HOME", "PERSONA_LANG", "PERSONA_SPACE", "PERSONA_GUEST", "PERSONA_SUPERVISED",
		"PERSONA_CONFIG", "PERSONA_TOKEN", "PERSONA_DATABASE_URL", "BASH_ENV", "ENV", "ZDOTDIR", "INVOCATION_ID",
		"XPC_SERVICE_NAME", "LISTEN_FDS", "LISTEN_PID", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"}
	hostPrefixes = []string{"PERSONA_SESSION_", "PERSONA_NODE_", "PERSONA_HUB_", "PERSONA_ASSISTANT", "PERSONA_AGENT",
		"PERSONA_EXTENSION_", "CLAUDE", "ANTHROPIC_", "CODEX_", "HERDR_", "XDG_"}
)

func fromHost(name string) bool {
	name, _ = compat.EnvNames(name) // the former name of a Persona variable too
	return slices.ContainsFunc(hostNames, func(n string) bool { return strings.EqualFold(n, name) }) ||
		slices.ContainsFunc(hostPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

// shortRootMost is the longest root that leaves room for the deepest socket a fixture makes below it: an extension's, in
// its manager's directory (extmgr), takes 78 of the 103 bytes sun_path holds on macOS.
const shortRootMost = 24

// shortRoot is the temporary directory with its symlinks resolved, or /tmp's where that one is too long for a socket
// below it (macOS: /private/var/folders/..., and the directory server_test_env.py makes).
func shortRoot() string {
	root := os.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if len(root) > shortRootMost && runtime.GOOS != "windows" {
		if real, err := filepath.EvalSymlinks("/tmp"); err == nil {
			return real
		}
	}
	return root
}

// ShortDir is a temporary directory of the test with a path short enough for a Unix socket below it, which t.TempDir's,
// with the test's name in it, is not. It works in a package without Main too.
func ShortDir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp(shortRoot(), "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// goPaths are the Go settings whose defaults come from the home directory.
var goPaths = []string{"GOENV", "GOPATH", "GOMODCACHE", "GOCACHE"}

// goEnv returns goPaths as the go tool resolves them now, leaving out empty ones; nothing when there is no go tool.
// A variable, so a test can stand in for the go tool.
var goEnv = func() map[string]string {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, goBin, append([]string{"env", "-json"}, goPaths...)...).Output()
	if err != nil {
		return nil
	}
	var all map[string]string
	if json.Unmarshal(out, &all) != nil {
		return nil
	}
	pinned := map[string]string{}
	for _, k := range goPaths {
		if v := all[k]; v != "" {
			pinned[k] = v
		}
	}
	return pinned
}

// set changes the variables (an empty value unsets) and returns how to put them back.
func set(vars map[string]string) func() {
	type old struct {
		value string
		had   bool
	}
	saved := map[string]old{}
	for k, v := range vars {
		prev, had := os.LookupEnv(k)
		saved[k] = old{prev, had}
		if v == "" {
			_ = os.Unsetenv(k)
		} else {
			_ = os.Setenv(k, v)
		}
	}
	return func() {
		for k, o := range saved {
			if o.had {
				_ = os.Setenv(k, o.value)
			} else {
				_ = os.Unsetenv(k)
			}
		}
	}
}

// leftBehind lists the files under <home>/.persona, relative to home.
func leftBehind(home string) []string {
	var files []string
	root := filepath.Join(home, ".persona")
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(home, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if _, err := os.Lstat(root); err == nil && len(files) == 0 {
		files = append(files, ".persona") // an empty directory is still a write
	}
	return files
}
