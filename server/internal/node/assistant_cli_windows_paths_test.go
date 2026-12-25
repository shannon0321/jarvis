package node

import (
	"io"
	"log"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// The scripts the node hands Git Bash as an argument cross the native process → Git Bash boundary on Windows, which
// eats the backslashes shellQuote escapes and leaves an unmatched quote (#5487). Their native paths go with forward
// slashes and no backslash in the quoting, and a POSIX shell reads them back as the intended paths: sh here, Git Bash
// started natively on Windows (shellRun).

// windowsScriptNode is a node building its scripts for Windows, with bin as its personad and managed launchers.
func windowsScriptNode(t *testing.T, bin string, managed ...string) *Node {
	t.Helper()
	old := shellScriptGOOS
	shellScriptGOOS = "windows"
	t.Cleanup(func() { shellScriptGOOS = old })
	n := &Node{bin: bin, home: t.TempDir(), dir: t.TempDir(), logger: log.New(io.Discard, "", 0)}
	n.managed.byID = map[string]proto.ManagedLauncher{}
	for _, name := range managed {
		n.managed.byID[name] = proto.ManagedLauncher{Name: name}
	}
	return n
}

// slashed is a native path as the scripts must hand it to Git Bash.
func slashed(path string) string { return strings.ReplaceAll(path, `\`, "/") }

// wordsProbe prefixes a launch script with a function printing each of its words, so a shell reports how it parsed the
// script instead of running the launcher.
const wordsProbe = `words() { printf '%s\n' "$@"; }; words `

// checkScriptWords fails unless script (a command line of the scripts above) has no backslash and the shell parses it
// into want.
func checkScriptWords(t *testing.T, script string, want ...string) {
	t.Helper()
	if strings.Contains(script, `\`) {
		t.Fatalf("backslash in the Git Bash script: %s", script)
	}
	out, err := shellRun(t, wordsProbe+script)
	if err != nil {
		t.Fatalf("the shell rejected %s: %v\n%s", script, err, out)
	}
	if got := strings.Split(strings.TrimSuffix(out, "\n"), "\n"); !slices.Equal(got, want) {
		t.Fatalf("the shell read %q, want %q (script %s)", got, want, script)
	}
}

// icScript is the -ic script of cmd's arguments.
func icScript(t *testing.T, args []string) string {
	t.Helper()
	i := slices.Index(args, "-ic")
	if i < 0 || i+2 >= len(args) || args[i+2] != "persona" {
		t.Fatalf("not a -ic launch: %q", args)
	}
	prefix := "echo " + assistantShellReady + "; "
	return strings.TrimPrefix(args[i+1], prefix)
}

func TestAssistantCLICommandWindowsPathsUseForwardSlashes(t *testing.T) {
	useShellLauncherNames(t)
	for _, c := range []struct {
		name, launcher, profile, bin string
		managed                      bool
	}{
		{"profile", "claude", `C:\Users\Example\.persona\profiles\claude`, `C:\Persona\personad.exe`, false},
		{"profile with a space", "claude", `C:\Users\Example User\.persona\profiles\claude`, `C:\Persona\personad.exe`, false},
		{"profile with an apostrophe", "claude", `C:\Users\O'Example\.persona\profiles\claude`, `C:\Persona\personad.exe`, false},
		{"managed launcher", "work", `C:\Users\Example User\.persona\profiles\work`, `C:\Program Files\Persona\personad.exe`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var n *Node
			if c.managed {
				n = windowsScriptNode(t, c.bin, c.launcher)
			} else {
				n = windowsScriptNode(t, c.bin)
			}
			cmd := n.assistantCLICommand("bash", c.launcher, n.dir, []string{"-p"}, []string{"CLAUDE_CONFIG_DIR=" + c.profile})
			start := shellcmd.Invocation(c.launcher)
			if c.managed {
				start = "exec " + scriptPath(c.bin) + " launch " + c.launcher + ` "$@"`
			}
			want := "export CLAUDE_CONFIG_DIR=" + scriptPath(c.profile) + "; " + start
			if got := icScript(t, cmd.Args); got != want || strings.Contains(got, "\\") {
				t.Fatalf("script = %q, want %q", got, want)
			}

		})
	}
}

// The Codex assistant's app-server starts a managed launcher's personad from the same kind of script.
func TestCodexAssistantCommandWindowsPathsUseForwardSlashes(t *testing.T) {
	const bin = `C:\Program Files\Persona\personad.exe`
	n := windowsScriptNode(t, bin, "box")
	cmd := n.codexAssistantCommand("bash", "box", []string{"--listen", "stdio://"})
	want := "exec " + scriptPath(bin) + ` launch box "$@"`
	if script := icScript(t, cmd.Args); script != want {
		t.Fatalf("script = %q, want %q", script, want)
	}
	if got := cmd.Args[len(cmd.Args)-3:]; !slices.Equal(got, []string{"--listen", "stdio://", "app-server"}) {
		t.Fatalf("app-server argv = %q", got)
	}

}

// Other platforms keep their paths exactly as shellQuote has them, backslashes included.
func TestScriptPathsUnchangedOffWindows(t *testing.T) {
	old := shellScriptGOOS
	shellScriptGOOS = "linux"
	t.Cleanup(func() { shellScriptGOOS = old })
	const profile, bin = `/home/a\b/O'profile`, `/opt/a\b/personad`
	n := &Node{bin: bin, home: t.TempDir(), dir: t.TempDir(), logger: log.New(io.Discard, "", 0)}
	n.managed.byID = map[string]proto.ManagedLauncher{"work": {Name: "work"}}
	cmd := n.assistantCLICommand("/bin/sh", "work", n.dir, nil, []string{"CLAUDE_CONFIG_DIR=" + profile})
	want := "export CLAUDE_CONFIG_DIR=" + shellQuote(profile) + "; exec " + shellQuote(bin) + ` launch work "$@"`
	if got := icScript(t, cmd.Args); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := n.codexAssistantCommand("/bin/sh", "work", nil).Args[2], "exec "+shellQuote(bin)+` launch work "$@"`; got != want {
		t.Fatalf("codex: got %q, want %q", got, want)
	}

}

// scriptPath on Windows: forward slashes, and an apostrophe as '"'"' so no backslash is left in the quoting.
func TestScriptPathWindowsQuoting(t *testing.T) {
	old := shellScriptGOOS
	shellScriptGOOS = "windows"
	t.Cleanup(func() { shellScriptGOOS = old })
	for in, want := range map[string]string{
		`C:\Persona\personad.exe`:    `'C:/Persona/personad.exe'`,
		`C:\Program Files\Persona`:   `'C:/Program Files/Persona'`,
		`C:\Users\O'Example\profile`: `'C:/Users/O'"'"'Example/profile'`,
		`C:\Users\O'Ex$am"p!e`:       `'C:/Users/O'"'"'Ex$am"p!e'`,
	} {
		if got := scriptPath(in); got != want {
			t.Errorf("scriptPath(%q) = %s, want %s", in, got, want)
		}
		checkScriptWords(t, scriptPath(in), slashed(in))
	}
}

// One question to a launcher's CLI (a sign-in, a one-question run) runs through the same script, and its arguments, native
// paths among them, are arguments of their own that no shell reads again.
func TestLauncherCmdWindowsPaths(t *testing.T) {
	const bin = `C:\Program Files\Persona\personad.exe`
	const settings = `C:\Users\O'Example\AppData\Local\Temp\persona-auth-1\auth-settings.json`
	n := windowsScriptNode(t, bin, "work")
	shell, err := interactiveShell()
	if err != nil {
		t.Skip(err)
	}
	if runtime.GOOS == "windows" {
		t.Setenv("CLAUDE_CODE_GIT_BASH_PATH", shell)
	}
	args := []string{"--settings", settings, "auth", "status", "--json"}
	cmd, err := n.launcherCmd(t.Context(), "work", "", args...)
	if err != nil {
		t.Fatal(err)
	}
	script, ok := strings.CutSuffix(icScript(t, cmd.Args), ` "$@"`)
	if !ok || !slices.Equal(cmd.Args[4:], args) {
		t.Fatalf("command = %q", cmd.Args)
	}
	checkScriptWords(t, strings.TrimPrefix(script, "exec "), slashed(bin), "launch", "work")
}

// On Windows the assistant's claude names its profile with forward slashes and every other start with backslashes:
// read back from the running claudes, they are one directory.
func TestScannedConfigDirsWindowsAreOneDirectory(t *testing.T) {
	old := claudeScanGOOS
	claudeScanGOOS = "windows"
	t.Cleanup(func() { claudeScanGOOS = old })
	const native = `C:\Users\Example User\.persona\profiles\claude`
	n := &Node{home: t.TempDir(), paths: map[string]string{}, cdirs: newClaudeDirs()}
	scanned := map[int]procEnv{1: {ConfigDir: native}, 2: {ConfigDir: slashed(native)}}
	if runtime.GOOS == "windows" { // filepath.Clean drops a trailing \ only there
		scanned[3] = procEnv{ConfigDir: slashed(native) + "/"}
	}
	n.cdirs.scan = func() map[int]procEnv { return scanned }
	n.refreshClaudeDirs()
	if !slices.Equal(n.cdirs.found, []string{native}) {
		t.Fatalf("found %q, want only %q", n.cdirs.found, native)
	}
	if got := scannedConfigDir("darwin", "/Users/a/b/"); got != "/Users/a/b/" {
		t.Fatalf("off Windows the directory changed: %q", got)
	}
}
