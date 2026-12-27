package node

import (
	"context"
	"log"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/applaunch"
	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// nativePath pins the executable from shell discovery before any profile
// switch. Names without an installed CLI retain their shell definition.
func nativePath(name string) string {
	launcherCache.Lock()
	path := launcherCache.native[name]
	home := launcherCache.nativeHome
	launcherCache.Unlock()
	if path != "" && home == userHome() {
		return path
	}
	if builtinStructuredKind(name) {
		return structuredExecutable(name)
	}
	return ""
}

func (n *Node) shellPolicy(name string) string {
	if n == nil || shellScriptGOOS == "windows" {
		return ""
	}
	return launchpolicy.Shell(n.bin, n.dir, name)
}

// paneLaunch scopes the environment to the command in a terminal tab.
// The interactive shell must retain its own environment after the agent exits.
func (n *Node) paneLaunch(name, command string, shells ...string) string {
	cmd := n.agentStartCommand(command, shellQuote, shells...)
	if n.managedLaunchCommand(name, scriptPath) != "" {
		return cmd
	}
	for _, shell := range startCommandShells(shells) {
		switch strings.TrimPrefix(filepath.Base(shell), "-") {
		case "bash", "zsh":
			if prefix := n.shellPolicy(name); prefix != "" {
				return "( " + prefix + cmd + " )"
			}
		}
	}
	return cmd
}

// launcherScript starts launcher name in the owner's interactive shell, once its startup files are read, with the script's
// own arguments as the CLI's: an installed CLI by the path the login shell finds it at, anything else as the shell knows
// the name (a function, an alias, a script), a provider kept in Persona through personad. Whatever starts a launcher
// outside a terminal runs it: its driver, the assistant's engines, one question to the CLI (launcherCmd). setup is run
// first, after the startup files, so that they cannot replace what it sets; "" leaves the launcher as it is.
func (n *Node) launcherScript(name, setup string) string {
	if command := n.managedLaunchCommand(name, scriptPath); command != "" {
		return setup + "exec " + command + ` "$@"`
	}
	if !shellcmd.NameRe.MatchString(name) || proto.IsExternalLauncher(name) {
		return "exit 127" // only externalCLICommand may run a locally registered adapter
	}
	if setup == "" && n != nil {
		setup = claudeprofile.StartDirSetup(name, n.claudeStartDir.Load(), n.home, scriptPath)
	}
	if command := n.declaredCommand(name); command != nil {
		words := []string{scriptPath(command[0])}
		for _, word := range command[1:] {
			words = append(words, shellQuote(word))
		}
		return setup + n.shellPolicy(name) + "exec " + strings.Join(words, " ") + ` "$@"`
	}
	return setup + n.programScript(name, nativePath(name))
}

// declaredLaunchers adds the launchers this computer's owner declares.
func (n *Node) declaredLaunchers(list []proto.Launcher) []proto.Launcher {
	declared, err := applaunch.Load(n.dir)
	if err != nil {
		log.Printf("node: %v", err)
	}
	return applaunch.Merge(list, declared)
}

func (n *Node) declaredLauncher(name string) (applaunch.Launcher, bool) {
	if n != nil {
		list, _ := applaunch.Load(n.dir)
		for _, l := range list {
			if l.Name == name {
				return l, true
			}
		}
	}
	return applaunch.Launcher{}, false
}

func (n *Node) declaredCommand(name string) []string {
	l, _ := n.declaredLauncher(name)
	return l.Command
}

// programScript is launcherScript for the program at path; "" is what the shell makes of name.
func (n *Node) programScript(name, path string) string {
	if filepath.IsAbs(path) {
		return n.shellPolicy(name) + "exec " + scriptPath(path) + ` "$@"`
	}
	return n.shellPolicy(name) + shellcmd.Invocation(name)
}

// launcherCmd asks launcher name's CLI one thing, outside a session: it runs with args and ends, with everything it
// started, when ctx does.
func (n *Node) launcherCmd(ctx context.Context, name, setup string, args ...string) (*exec.Cmd, error) {
	return shellCmd(ctx, n.launcherScript(name, setup), args...)
}

// shellCmd runs script in the interactive shell with args as its own.
func shellCmd(ctx context.Context, script string, args ...string) (*exec.Cmd, error) {
	shell, err := interactiveShell()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, shell, append([]string{"-ic", script, "persona"}, args...)...)
	killGroupOnCancel(cmd)
	msysCmdLine(cmd)
	return cmd, nil
}

// The login shell is bash on many Linux machines (no zsh at all, or a login shell left at bash): launcherScript then
// prints `alias -p` (bash has no zsh's (z) and (Q) to split the words itself, and bash 3.2 on macOS no BASH_ALIASES),
// marked by bashAliasMark, and shellcmd.BashAliases turns it into the records zsh prints, so the same parsers read both.
const bashAliasMark = "\x02"

// launcherShell is the shell the launchers are listed and started in (loginShellProgram) and the rc file that defines
// them there, for the group titles in Settings › Model providers: zsh reads ~/.zshrc; bash run interactively (`bash -ic`, also Git
// Bash on Windows) reads ~/.bashrc.
func launcherShell() (shell, rcFile string) {
	if strings.TrimSuffix(filepath.Base(loginShellProgram()), ".exe") == "zsh" {
		return "zsh", "~/.zshrc"
	}
	return "bash", "~/.bashrc"
}

// passwdShell is the base name of the login shell of uid in an /etc/passwd file; "" when it has no entry.
func passwdShell(passwd string, uid int) string {
	id := strconv.Itoa(uid)
	for _, line := range strings.Split(passwd, "\n") {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) == 7 && f[2] == id && f[6] != "" {
			return filepath.Base(f[6])
		}
	}
	return ""
}
