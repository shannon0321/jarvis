package devices

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devices/deployment"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// loginShells are the shells on this machine an ssh target's login shell could be: sshd hands the remote command to
// it as `<shell> -c <command>`, so a remote command must mean the same in each (fish and csh are not POSIX shells).
func loginShells(t *testing.T) []string {
	t.Helper()
	var found []string
	for _, sh := range []string{"sh", "bash", "zsh", "dash", "fish", "csh", "tcsh"} {
		if p, err := exec.LookPath(sh); err == nil {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		t.Skip("no shell")
	}
	return found
}

// The command the hub runs over ssh installs the gzipped binary from stdin at the node's path (~ expanded, a path
// with a quote, a backslash or a ! kept whole), leaves no temporary file behind, and keeps the machine's resident node,
// whatever the machine's login shell is (#1770: on a machine whose login shell is fish it failed at `b=`).
func TestDeployScriptInstallsTheBinary(t *testing.T) {
	for _, shell := range loginShells(t) {
		for _, bin := range []string{"~/.persona/bin/personad", "~/odd 'dir'/personad", `~/back\\slash \'q/personad`, "~/bang!x/personad"} {
			t.Run(filepath.Base(shell)+"/"+bin, func(t *testing.T) { testDeployScript(t, shell, bin) })
		}
	}
}

func deployDigest(t *testing.T, gz *bytes.Buffer) string {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(gz.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	h := sha256.New()
	if _, err := io.Copy(h, z); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func testDeployScript(t *testing.T, shell, bin string) {
	home := t.TempDir()
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte("#!/bin/sh\necho new\n"))
	_ = zw.Close()
	pkilled := fakePkill(t)
	cmd := exec.Command(shell, "-c", deployment.Script(bin, deployDigest(t, &gz), false))
	cmd.Env = shellEnv(home, filepath.Dir(pkilled))
	cmd.Stdin = &gz
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if called, _ := os.ReadFile(pkilled); len(called) != 0 {
		t.Fatalf("the live node was signaled: %q", called)
	}
	path := filepath.Join(home, strings.TrimPrefix(bin, "~/"))
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "#!/bin/sh\necho new\n" {
		t.Fatalf("%q %v", data, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o755 {
		t.Errorf("mode %v", st.Mode())
	}
	if _, err := os.Stat(path + ".new"); err == nil {
		t.Error(".new left behind")
	}
}

// A staged file that cannot run `version` must never replace the resident binary or stop the working node (#5097).
func TestDeployScriptRejectsAnUnusableBinary(t *testing.T) {
	for _, shell := range loginShells(t) {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			home := t.TempDir()
			bin := filepath.Join(home, "personad")
			old := []byte("#!/bin/sh\necho old\n")
			if err := os.WriteFile(bin, old, 0o755); err != nil {
				t.Fatal(err)
			}
			var gz bytes.Buffer
			zw := gzip.NewWriter(&gz)
			_, _ = zw.Write([]byte("not an executable\n"))
			_ = zw.Close()
			pkilled := fakePkill(t)
			cmd := exec.Command(shell, "-c", deployment.Script(bin, deployDigest(t, &gz), false))
			cmd.Env = shellEnv(home, filepath.Dir(pkilled))
			cmd.Stdin = &gz
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(strings.ToLower(string(out)), "version") {
				t.Fatalf("an unusable staged binary was accepted: %v %s", err, out)
			}
			got, readErr := os.ReadFile(bin)
			if readErr != nil || !bytes.Equal(got, old) {
				t.Fatalf("the resident binary changed: %q %v", got, readErr)
			}
			if called, _ := os.ReadFile(pkilled); len(called) != 0 {
				t.Fatalf("the working node was stopped: %q", called)
			}
			if _, statErr := os.Stat(bin + ".new"); !os.IsNotExist(statErr) {
				t.Fatalf("the rejected staged file remains: %v", statErr)
			}
		})
	}
}

// remote_bin may be a wrapper script that sets the node's environment (PERSONA_HOME, say) and execs the real personad:
// replacing it with the binary moved the node to another data directory and machine uid, and nothing of the wrapper
// was kept. The deploy refuses it and touches nothing; a binary it replaces is kept as .prev.
func TestDeployScriptKeepsAWrapper(t *testing.T) {
	for _, shell := range loginShells(t) {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			for _, tc := range []struct {
				name, old string
				replaced  bool
			}{
				{"wrapper", "#!/bin/sh\nPERSONA_HOME=\"$HOME/.persona-other\" exec \"$HOME/tools/personad\" \"$@\"\n", false},
				{"binary", "\x7fELF not really a binary\n", true},
			} {
				home := t.TempDir()
				bin := filepath.Join(home, ".local", "bin", "personad-wrapped")
				_ = os.MkdirAll(filepath.Dir(bin), 0o755)
				if err := os.WriteFile(bin, []byte(tc.old), 0o755); err != nil {
					t.Fatal(err)
				}
				var gz bytes.Buffer
				zw := gzip.NewWriter(&gz)
				_, _ = zw.Write([]byte("#!/bin/sh\necho new\n"))
				_ = zw.Close()
				pkilled := fakePkill(t)
				cmd := exec.Command(shell, "-c", deployment.Script("~/.local/bin/personad-wrapped", deployDigest(t, &gz), false))
				cmd.Env = shellEnv(home, filepath.Dir(pkilled))
				cmd.Stdin = &gz
				out, err := cmd.CombinedOutput()
				got, _ := os.ReadFile(bin)
				prev, prevErr := os.ReadFile(bin + ".prev")
				if tc.replaced {
					if err != nil || string(got) != "#!/bin/sh\necho new\n" {
						t.Errorf("%s: %v %s, file %q", tc.name, err, out, got)
					}
					if prevErr != nil || string(prev) != tc.old {
						t.Errorf("%s: the replaced binary is not kept as .prev: %q %v", tc.name, prev, prevErr)
					}
					continue
				}
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != deployment.ExitWrapper || !strings.Contains(string(out), bin) {
					t.Errorf("%s: %v %s", tc.name, err, out)
				}
				if string(got) != tc.old {
					t.Errorf("%s: the wrapper was replaced: %q", tc.name, got)
				}
				if called, _ := os.ReadFile(pkilled); len(called) != 0 {
					t.Errorf("%s: the node was restarted: %q", tc.name, called)
				}
				if _, err := os.Stat(bin + ".new"); err == nil {
					t.Errorf("%s: .new left behind", tc.name)
				}
				if prevErr == nil {
					t.Errorf("%s: .prev written for a file that was not replaced", tc.name)
				}
			}
		})
	}
}

// The hub says which file is a wrapper and what to update instead, not just the script's exit status.
func TestDeployRefusingAWrapperSaysSo(t *testing.T) {
	dir := t.TempDir()
	ssh := "#!/bin/sh\ncat >/dev/null\necho 'a script' >&2\nexit " + strconv.Itoa(deployment.ExitWrapper) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	bin := filepath.Join(dir, "personad")
	if err := os.WriteFile(bin, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Machine{cfg: MachineConfig{ID: "test-node", RemoteBin: "~/.local/bin/personad-wrapped"}}
	err := m.deploy(context.Background(), bin)
	var msg *i18n.Message
	if !errors.As(err, &msg) || msg.Key != "devices-deploy.wrapper" || msg.Args["path"] != "~/.local/bin/personad-wrapped" {
		t.Fatalf("deploy: %#v", err)
	}
	if text := i18n.T(i18n.En, msg.Key, msg.Args); !strings.Contains(text, "~/.local/bin/personad-wrapped") {
		t.Errorf("the message does not name the file: %q", text)
	}
}

// The ssh deploy keeps personad where it is when the build nodeBinary picked is persona-node, by its file name there.
func TestIsPersonaNodeBuild(t *testing.T) {
	for bin, want := range map[string]bool{"/h/.persona/bin/nodes/persona-node-darwin-arm64": true,
		"/h/.persona/bin/nodes/personad-darwin-arm64": false, "/h/persona-node-dir/personad-linux-amd64": false} {
		if isPersonaNodeBuild(bin) != want {
			t.Errorf("%s: %v", bin, !want)
		}
	}
}

// Redeploying persona-node over ssh never replaces a file that is not persona-node already (an install that made it
// personad after the node said what it runs), in every login shell; persona-node over persona-node, or where there is
// nothing yet, goes in as any build does.
func TestDeployScriptKeepsPersonad(t *testing.T) {
	for _, shell := range loginShells(t) {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			for _, tc := range []struct {
				name, existing string
				replaced       bool
			}{
				{"none", "", true},
				{"persona-node", `{"version":"v1","os":"linux","arch":"amd64","program":"persona-node"}`, true},
				{"personad", `{"version":"v1","os":"linux","arch":"amd64","program":"personad"}`, false},
				{"older personad", "", false}, // a build without node-update-check: usage on stderr, exit 2
			} {
				home := t.TempDir()
				bin := filepath.Join(home, ".persona", "bin", "persona-node")
				old := ""
				if tc.name != "none" {
					old = "[ \"$1\" = node-update-check ] || exit 0\n" // no #! line: sh runs it all the same, and it is no wrapper
					if tc.existing != "" {
						old += "echo '" + tc.existing + "'\n"
					} else {
						old += "echo usage >&2; exit 2\n"
					}
					_ = os.MkdirAll(filepath.Dir(bin), 0o755)
					_ = os.WriteFile(bin, []byte(old), 0o755)
				}
				var gz bytes.Buffer
				zw := gzip.NewWriter(&gz)
				_, _ = zw.Write([]byte("#!/bin/sh\necho new\n"))
				_ = zw.Close()
				pkilled := fakePkill(t)
				cmd := exec.Command(shell, "-c", deployment.Script("~/.persona/bin/persona-node", deployDigest(t, &gz), true))
				cmd.Env = shellEnv(home, filepath.Dir(pkilled))
				cmd.Stdin = &gz
				out, err := cmd.CombinedOutput()
				got, _ := os.ReadFile(bin)
				if tc.replaced {
					if err != nil || string(got) != "#!/bin/sh\necho new\n" {
						t.Errorf("%s: %v %s, file %q", tc.name, err, out, got)
					}
					continue
				}
				if err == nil || !strings.Contains(string(out), "not replacing it with persona-node") || string(got) != old {
					t.Errorf("%s: %v %s, file %q", tc.name, err, out, got)
				}
				if called, _ := os.ReadFile(pkilled); len(called) != 0 {
					t.Errorf("%s: the node was restarted: %q", tc.name, called)
				}
				if _, err := os.Stat(bin + ".new"); err == nil {
					t.Errorf("%s: .new left behind", tc.name)
				}
			}
		})
	}
}

// SSH deploys update the device's executable in place. The installed program's identity is independent of its path.
func TestRemoteTarget(t *testing.T) {
	node := proto.NodeInfo{Program: nodeproto.ProgramPersonaNode, Executable: "/home/u/.persona/bin/persona-node"}
	full := proto.NodeInfo{Program: nodeproto.ProgramPersonad, Executable: "/home/u/.persona/bin/personad"}
	custom := MachineConfig{RemoteBin: "/opt/persona/personad"}
	for _, tc := range []struct {
		cfg  MachineConfig
		info proto.NodeInfo
		bin  string
		want string
	}{
		{MachineConfig{}, node, "/hub/nodes/persona-node-linux-amd64", "/home/u/.persona/bin/persona-node"},
		{custom, node, "/hub/nodes/persona-node-linux-amd64", "/home/u/.persona/bin/persona-node"},
		{MachineConfig{}, proto.NodeInfo{}, "/hub/nodes/persona-node-linux-amd64", "~/.persona/bin/persona-node"},
		{MachineConfig{}, full, "/hub/nodes/personad-linux-amd64", "~/.persona/bin/personad"},
		{custom, full, "/hub/nodes/personad-linux-amd64", "/opt/persona/personad"},
		// personad landed in the device's file before: the node says personad, its file is still the device's.
		{custom, proto.NodeInfo{Program: nodeproto.ProgramPersonad, Executable: "/home/u/.persona/bin/persona-node"},
			"/hub/nodes/personad-linux-amd64", "/home/u/.persona/bin/persona-node"},
	} {
		if got := remoteTarget(tc.cfg, tc.info, tc.bin); got != tc.want {
			t.Errorf("%+v %s: %s, want %s", tc.info, filepath.Base(tc.bin), got, tc.want)
		}
	}
}

// isolateNodeBinaries points the node binary dir at a directory of this test: an exported PERSONA_HOME (an assistant's
// shell on the hub machine has one) or *_NODE_BINARIES would otherwise send these tests' files into the real one.
func isolateNodeBinaries(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PERSONA_NODE_BINARIES", dir)
	t.Setenv("PERSONA_NODE_BUNDLED", "")                             // the machine running the test may be a Docker hub's
	t.Setenv("PERSONA_HOME", filepath.Join(t.TempDir(), ".persona")) // the package cache, nowhere real
}

// shellEnv is the environment the deploy script runs in under each login shell: HOME is home, the PATH is stubs then the
// system's tools only, and nothing makes a shell read the developer's rc files (BASH_ENV, ENV, ZDOTDIR, fish through
// XDG_CONFIG_HOME) or points at their state (PERSONA_*).
func shellEnv(home, stubs string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "PATH", k == "HOME", k == "BASH_ENV", k == "ENV", k == "ZDOTDIR", strings.HasPrefix(k, "XDG_"),
			strings.HasPrefix(k, "PERSONA_"):
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HOME="+home, "ZDOTDIR="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"PATH="+stubs+string(os.PathListSeparator)+"/usr/bin:/bin")
}

// fakePkill puts a pkill first on PATH that only records its arguments (the returned file) and kills nothing. The
// deploy script ends with `pkill -f '[p]ersonad node --attach'`; run for real on a developer's machine it stops the
// resident node serving that machine (it did, every time the hub tests ran on a Mac with one: the machine went offline
// for a minute and a half).
func fakePkill(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "pkill.calls")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + deployment.Quote(calls) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "pkill"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return calls
}

// A word anyShellQuote quotes reads back unchanged in every login shell, quotes, backslashes and the characters each
// shell treats specially included.
func TestAnyShellQuoteReadsTheSameInEveryShell(t *testing.T) {
	words := []string{"", "plain", "it's", `back\slash`, `\\`, `\'`, `'\''`, `a"b`, "a!b", "!!", "!$", "$HOME ~ * ? [x] {a,b} `id` $(id) ! ; & | < > # %"}
	for _, shell := range loginShells(t) {
		for _, w := range words {
			out, err := exec.Command(shell, "-c", "printf '%s|' "+deployment.LoginShellQuote(w)).CombinedOutput()
			if err != nil || string(out) != w+"|" {
				t.Errorf("%s: %q read back as %q (%v)", filepath.Base(shell), w, out, err)
			}
		}
	}
}

// The remote command that starts a node over ssh is a plain command with arguments, which every login shell runs
// alike (#1770): it starts the node at ~/.persona/bin/personad with `node --stdio`.
func TestNodeCommandRunsInEveryShell(t *testing.T) {
	m := newMachine(newTestDevices(t), MachineConfig{ID: "box", Name: "Box", Kind: "ssh"})
	args := m.command(context.Background()).Args
	remote := args[len(args)-1]
	for _, shell := range loginShells(t) {
		home := t.TempDir()
		calls := filepath.Join(home, "calls")
		bin := filepath.Join(home, ".persona", "bin", "personad")
		_ = os.MkdirAll(filepath.Dir(bin), 0o755)
		_ = os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s|' \"$@\" > "+deployment.Quote(calls)+"\n"), 0o755)
		cmd := exec.Command(shell, "-c", remote)
		cmd.Env = append(os.Environ(), "HOME="+home)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %q: %v: %s", filepath.Base(shell), remote, err, out)
		}
		if got, _ := os.ReadFile(calls); string(got) != "node|--stdio|" {
			t.Errorf("%s: %q ran the node with %q", filepath.Base(shell), remote, got)
		}
	}
}

// An ssh that fails before reading the binary (auth failure, connect timeout) must not leave the goroutine that gzips
// the binary into it blocked on the pipe for good (#2377).
func TestDeployOverFailedSSHDoesNotLeakTheWriter(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\necho 'Permission denied (publickey).' >&2\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Incompressible and far larger than any pipe buffer, so the writer is still writing when ssh exits.
	data := make([]byte, 8<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "personad")
	if err := os.WriteFile(bin, data, 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Machine{cfg: MachineConfig{ID: "test-node"}}
	err := m.deploy(context.Background(), bin)
	if err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("deploy: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		var stacks bytes.Buffer
		_ = pprof.Lookup("goroutine").WriteTo(&stacks, 2)
		if !strings.Contains(stacks.String(), "deployment.Gzip.func") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the gzip writer is still running after deploy returned:\n%s", stacks.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStagedSSHRequiresExactServingVersion(t *testing.T) {
	d := newTestDevices(t)
	m := newMachine(d, MachineConfig{ID: "example", Kind: "ssh"})
	m.online, m.info.Version = true, "old-build"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.waitStagedSSH(ctx, "new-build"); !errors.Is(err, context.Canceled) {
		t.Fatalf("staged but still serving the old version: %v", err)
	}
	m.info.Version = "new-build"
	if err := m.waitStagedSSH(t.Context(), "new-build"); err != nil {
		t.Fatalf("exact version should confirm: %v", err)
	}
	// The hub moved on while the machine was busy, and its next build went over the staged one.
	d.cfg.HubVersion, m.info.Version = "newer-build", "newer-build"
	if err := m.waitStagedSSH(t.Context(), "new-build"); err != nil {
		t.Fatalf("the hub's own build should end the wait: %v", err)
	}
}

func TestDeployChecksumMismatchKeepsExistingExecutable(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "personad")
	old := []byte("old executable")
	if err := os.WriteFile(bin, old, 0o700); err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte("#!/bin/sh\ntrue\n"))
	_ = zw.Close()
	cmd := exec.Command("sh", "-c", deployment.Script(bin, strings.Repeat("0", 64), false))
	cmd.Stdin = &gz
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "checksum mismatch") {
		t.Fatalf("wrong digest: %s %v", out, err)
	}
	if data, err := os.ReadFile(bin); err != nil || !bytes.Equal(data, old) {
		t.Fatalf("old executable lost: %s %v", data, err)
	}
}

func TestDeployScriptChecksMacSigningBeforeSwap(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		exit        int
	}{
		{"legacy", `{"version":"old"}`, 0},
		{"malformed", "broken", 1},
		{"signing refused", `{"sign_install":true}`, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "persona-node")
			if err := os.WriteFile(bin, []byte("original"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "uname"), []byte("#!/bin/sh\necho Darwin\n"), 0755); err != nil {
				t.Fatal(err)
			}
			const candidate = `#!/bin/sh
case "$*" in
  version) exit 0 ;;
  node-update-check) echo "$REPLY" ;;
  "node sign-install $HOME/persona-node") exit 7 ;;
  *) exit 9 ;;
esac
`
			var gz bytes.Buffer
			writer := gzip.NewWriter(&gz)
			_, _ = writer.Write([]byte(candidate))
			_ = writer.Close()
			cmd := exec.Command("sh", "-c", deployment.Script(bin, deployDigest(t, &gz), false))
			cmd.Env = append(shellEnv(dir, dir), "REPLY="+tc.reply)
			cmd.Stdin = &gz
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState.ExitCode() != tc.exit {
				t.Fatalf("exit %v, want %d: %s", err, tc.exit, out)
			}
			want := "original"
			if tc.exit == 0 {
				want = candidate
			}
			if got, err := os.ReadFile(bin); err != nil || string(got) != want {
				t.Fatalf("installed %q: %v", got, err)
			}
		})
	}
}
