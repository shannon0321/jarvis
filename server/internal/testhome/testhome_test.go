package testhome

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/identity"
)

// quiet is Main without the message about a write to ~/.persona, which these tests provoke on purpose.
func quiet(run func() int) int { return runIn(run, io.Discard) }

// The tests run with an empty HOME and no PERSONA_HOME, and both come back afterwards.
func TestMainGivesAnEmptyHomeAndRestoresTheEnvironment(t *testing.T) {
	t.Setenv("HOME", "/real/home")
	t.Setenv("PERSONA_HOME", "/real/state")
	t.Setenv(isolated, "")
	_ = os.Unsetenv(isolated)
	var home string
	code := quiet(func() int {
		home = os.Getenv("HOME")
		if home == "/real/home" || os.Getenv("PERSONA_HOME") != "" {
			t.Errorf("HOME=%q PERSONA_HOME=%q", home, os.Getenv("PERSONA_HOME"))
		}
		if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
			t.Errorf("not an empty directory: %v %v", entries, err)
		}
		return 0
	})
	if code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if os.Getenv("HOME") != "/real/home" || os.Getenv("PERSONA_HOME") != "/real/state" {
		t.Fatalf("not restored: HOME=%q PERSONA_HOME=%q", os.Getenv("HOME"), os.Getenv("PERSONA_HOME"))
	}
	if _, ok := os.LookupEnv(isolated); ok {
		t.Fatal("the marker is still set")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("the throw-away home is still there: %v", err)
	}
}

// What the machine exports for itself stays out, a test's own switches stay, and a temporary directory is where its path
// says it is and short enough for a socket.
func TestMainShowsNoneOfTheHost(t *testing.T) {
	_, legacy := compat.EnvNames("PERSONA_SESSION_ID")
	host := []string{"PERSONA_SESSION_ID", legacy, "CLAUDE_CONFIG_DIR", "CLAUDECODE", "CODEX_HOME", "HERDR_SESSION",
		"XPC_SERVICE_NAME", "HTTPS_PROXY", "https_proxy", "no_proxy"}
	for _, name := range append(host, "PERSONA_TEST_SWITCH", "PERSONA_LIVE_SWITCH") {
		t.Setenv(name, "from the host")
	}
	link := filepath.Join(ShortDir(t), "tmp")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	t.Setenv("TMPDIR", link)
	t.Setenv(isolated, "")
	_ = os.Unsetenv(isolated)
	code := quiet(func() int {
		for _, name := range host {
			if v, ok := os.LookupEnv(name); ok {
				t.Errorf("%s=%q in the tests", name, v)
			}
		}
		if os.Getenv("PERSONA_TEST_SWITCH") == "" || os.Getenv("PERSONA_LIVE_SWITCH") == "" {
			t.Error("a test's own switch was taken away")
		}
		dir := ShortDir(t)
		if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
			t.Errorf("%s is really %s (%v)", dir, real, err)
		}
		if len(dir) > shortRootMost+len("/s1234567890") {
			t.Errorf("%s: %d bytes, too long for a socket below it", dir, len(dir))
		}
		return 0
	})
	if code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if os.Getenv("CODEX_HOME") != "from the host" || os.Getenv("TMPDIR") != link {
		t.Fatal("the environment was not restored")
	}
}

// The machine's own coding CLIs, and the owner's wrappers of them, are not found: a test that reached one would run it on
// the owner's account. Everything else in the same directory still is, and a live test that is asked for gets them back.
func TestMainHidesTheCodingCLIs(t *testing.T) {
	bin, plain := t.TempDir(), t.TempDir()
	for _, name := range []string{"claude", "claude-wrapped", "codex", "agy", "tool", "claudette"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := strings.Join([]string{plain, bin, "", filepath.Join(plain, "missing")}, string(os.PathListSeparator))
	t.Setenv("PATH", path)
	t.Setenv(live, "")
	for _, asked := range []bool{false, true} {
		if asked {
			t.Setenv(live, "1")
		}
		t.Setenv(isolated, "")
		_ = os.Unsetenv(isolated)
		quiet(func() int {
			for _, name := range []string{"claude", "claude-wrapped", "codex", "agy"} {
				if _, err := exec.LookPath(name); (err == nil) != asked {
					t.Errorf("%s found %v, want %v", name, err == nil, asked)
				}
			}
			for _, name := range []string{"tool", "claudette"} {
				if _, err := exec.LookPath(name); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
			if got := filepath.SplitList(os.Getenv("PATH")); len(got) != 4 || got[0] != plain || got[3] != filepath.Join(plain, "missing") {
				t.Errorf("PATH %q", got)
			}
			return 0
		})
		if got := os.Getenv("PATH"); got != path {
			t.Fatalf("PATH was not restored: %q", got)
		}
	}
}

// Both ways to run the tests hide the programs of every declared engine: this package's and server_test_env.py's.
func TestEveryEnginesProgramsAreHidden(t *testing.T) {
	var want []string
	for _, family := range []harnesspolicy.Family{harnesspolicy.FamilyStreamJSON, harnesspolicy.FamilyAppServer, harnesspolicy.FamilyACP} {
		for _, e := range harnesspolicy.EnginesOf(family) {
			want = append(want, e.ID)
			if e.AppServer.Executable != "" {
				want = append(want, e.AppServer.Executable)
			}
		}
	}
	slices.Sort(want)
	if want = slices.Compact(want); !slices.Equal(programs, want) {
		t.Errorf("programs %v, the engines' are %v", programs, want)
	}
	wrapper, err := os.ReadFile("../../../scripts/test/server_test_env.py")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?m)^PROGRAMS = \((.*)\)$`).FindSubmatch(wrapper)
	if list == nil {
		t.Fatal("server_test_env.py has no PROGRAMS")
	}
	if got := strings.Split(strings.ReplaceAll(string(list[1]), `"`, ""), ", "); !slices.Equal(got, programs) {
		t.Errorf("server_test_env.py hides %v, want %v", got, programs)
	}
}

// PERSONA_HOME's former name goes too: with PERSONA_HOME unset, identity reads it, and a test's state directory was the
// one it named (a Persona of an older install) instead of the throw-away home's. It comes back afterwards.
func TestMainClearsTheFormerStateVariable(t *testing.T) {
	_, legacy := compat.EnvNames("PERSONA_HOME")
	t.Setenv("HOME", "/real/home")
	t.Setenv("PERSONA_HOME", "/real/state")
	t.Setenv(legacy, "/real/former-state")
	t.Setenv(isolated, "")
	_ = os.Unsetenv(isolated)
	code := quiet(func() int {
		home := os.Getenv("HOME")
		if v, ok := os.LookupEnv(legacy); ok {
			t.Errorf("%s=%q in the tests", legacy, v)
		}
		if got, want := identity.DataDir(home), filepath.Join(home, ".persona"); got != want {
			t.Errorf("state directory %q, want %q", got, want)
		}
		return 0
	})
	if code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if os.Getenv(legacy) != "/real/former-state" {
		t.Fatalf("not restored: %s=%q", legacy, os.Getenv(legacy))
	}
}

// Anything written under <HOME>/.persona fails the run, even when the tests passed; state under PERSONA_HOME does not.
func TestMainFailsWhenTheDefaultStateDirectoryIsWritten(t *testing.T) {
	t.Setenv("HOME", "/real/home")
	t.Setenv("PERSONA_HOME", "")
	t.Setenv(isolated, "")
	_ = os.Unsetenv(isolated)
	write := func(dir string) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manager.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if code := quiet(func() int { write(filepath.Join(os.Getenv("HOME"), ".persona", "managers")); return 0 }); code != 1 {
		t.Fatalf("a write to the default directory: exit code %d", code)
	}
	if code := quiet(func() int { _ = os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".persona"), 0o700); return 0 }); code != 1 {
		t.Fatalf("an empty default directory: exit code %d", code)
	}
	if code := quiet(func() int { return 3 }); code != 3 {
		t.Fatalf("a failing run keeps its code: %d", code)
	}
	if code := quiet(func() int {
		own := filepath.Join(t.TempDir(), "state")
		t.Setenv("PERSONA_HOME", own)
		write(own)
		return 0
	}); code != 0 {
		t.Fatalf("state under PERSONA_HOME: exit code %d", code)
	}
}

// A test binary a test starts again keeps the HOME and PERSONA_HOME it was given.
func TestMainLeavesAChildAlone(t *testing.T) {
	t.Setenv(isolated, "/parent/home")
	t.Setenv("HOME", "/parent/home")
	t.Setenv("PERSONA_HOME", "/parent/state")
	code := quiet(func() int {
		if os.Getenv("HOME") != "/parent/home" || os.Getenv("PERSONA_HOME") != "/parent/state" {
			t.Errorf("replaced: HOME=%q PERSONA_HOME=%q", os.Getenv("HOME"), os.Getenv("PERSONA_HOME"))
		}
		return 0
	})
	if code != 0 {
		t.Fatalf("exit code %d", code)
	}
}

// The Go settings that hang off the home directory keep their values inside the run and come back afterwards.
func TestMainPinsTheGoPathsToTheRealHome(t *testing.T) {
	t.Setenv("HOME", "/real/home")
	t.Setenv(isolated, "")
	_ = os.Unsetenv(isolated)
	t.Setenv("GOMODCACHE", "")
	_ = os.Unsetenv("GOMODCACHE")
	stub := map[string]string{"GOENV": "/real/home/.config/go/env", "GOMODCACHE": "/real/home/go/pkg/mod"}
	real := goEnv
	goEnv = func() map[string]string { return stub }
	t.Cleanup(func() { goEnv = real })
	code := quiet(func() int {
		for k, v := range stub {
			if got := os.Getenv(k); got != v {
				t.Errorf("%s=%q inside the run, want %q", k, got, v)
			}
		}
		return 0
	})
	if code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if _, ok := os.LookupEnv("GOMODCACHE"); ok {
		t.Fatal("GOMODCACHE is still set after the run")
	}
}

// With the real go tool, a child `go env` under the throw-away HOME reports the same module cache and env file.
func TestMainKeepsTheGoToolsSettings(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool:", err)
	}
	t.Setenv(isolated, "")
	_ = os.Unsetenv(isolated)
	query := func() string {
		out, err := exec.Command(goBin, "env", "GOENV", "GOMODCACHE", "GOCACHE", "GOPROXY").Output()
		if err != nil {
			t.Fatalf("go env: %v", err)
		}
		return strings.TrimSpace(string(out))
	}
	want := query()
	var got string
	if code := quiet(func() int { got = query(); return 0 }); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if got != want {
		t.Fatalf("go env under the throw-away HOME:\n%s\nwant\n%s", got, want)
	}
}
