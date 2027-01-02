package node

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness/skillscope"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

func (n *Node) codexAssistantArgs(key, home string, windows ...int) ([]string, bool) {
	personaMCPOnly := n.hubSupportsPersonaContracts()
	args := codexArgsForHome(n.bin, key, home, !personaMCPOnly, windows...)
	return append(args, "-c", "features.mcp_tool_list_changed=true"), personaMCPOnly
}

// codexArgsForHome: windows[0] is a compact limit to pass (a managed launcher's declared one, #3066, capped for the
// main conversation, #7314); none or 0 passes none, and Codex compacts by its config or its model's default.
func codexArgsForHome(bin, key, home string, legacyMCP bool, windows ...int) []string {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) } // a JSON string is a TOML basic string
	mcpEnv := "{PERSONA_ASSISTANT=" + q("1") + ",PERSONA_SESSION_ID=" + q(key)
	if home != "" {
		mcpEnv += ",PERSONA_HOME=" + q(home)
	}
	mcpEnv += "}"
	args := []string{
		"-c", "features.default_mode_request_user_input=true",
		"-c", "mcp_servers.persona.command=" + q(bin),
		"-c", `mcp_servers.persona.args=["mcp"]`,
		"-c", "mcp_servers.persona.env=" + mcpEnv,
		"-c", fmt.Sprintf("mcp_servers.persona.tool_timeout_sec=%d", codexToolTimeout),
		"-c", "mcp_servers.persona.startup_timeout_sec=30",
		// Commands get the process's environment like Claude's Bash does: the default excludes (*KEY*, *TOKEN*…)
		// would strip the credentials of a gate that still puts them there (auth env, gateproxy.go), and its command
		// would fail.
		"-c", "shell_environment_policy.inherit=" + q("all"),
		"-c", "shell_environment_policy.ignore_default_excludes=true",
		// The assistant's memory is the one the app's "Memory" page shows, shared with Claude; Codex's
		// own (~/.codex/memories) is one store for every Codex on the machine, so it stays off here.
		"-c", "features.memories=false",
		// The ChatGPT apps of a ChatGPT sign-in (codex_apps: every connector of that account) are declared in full in
		// every request, inside code mode's exec tool: measured at ~140k tokens of a ~195k request on one install, for
		// tools the assistant never calls (it has Persona's own). Off here; the machine's own Codex keeps them (#10275).
		"-c", "features.apps=false",
	}
	if len(windows) > 0 && windows[0] > 0 {
		args = append(args, "-c", fmt.Sprintf("model_auto_compact_token_limit=%d", windows[0]))
	}
	if legacyMCP {
		return compat.CodexMCPAliases(args)
	}
	return args
}

// codexScript is launcherScript for a Codex that says where its requests come from (modelSourceEnvironment): the source is
// added at the native hop, after a launcher has exported its own environment and supplied its flags. personad adds it for
// a provider kept in Persona.
func (n *Node) codexScript(launcher string) string {
	script := n.launcherScript(launcher, "")
	switch {
	case n.managedLaunchCommand(launcher, scriptPath) != "":
		return script
	case nativePath(launcher) != "":
		return `if [[ -n "${PERSONA_MODEL_SOURCE_BIN-}" && -n "${PERSONA_MODEL_SOURCE_HOSTS-}" ]]; then ` + n.shellPolicy(launcher) +
			`exec "$PERSONA_MODEL_SOURCE_BIN" model-source ` + launcher + ` "$@"; fi
` + script
	}
	return codexSourceShell + script
}

// codexCmd is launcherCmd for such a Codex.
func (n *Node) codexCmd(ctx context.Context, launcher string, args ...string) (*exec.Cmd, error) {
	return shellCmd(ctx, n.codexScript(launcher), args...)
}

const codexSourceShell = `if [[ -n "${PERSONA_MODEL_SOURCE_BIN-}" && -n "${PERSONA_MODEL_SOURCE_HOSTS-}" ]]; then
  function __persona_source_codex { "$PERSONA_MODEL_SOURCE_BIN" model-source codex "$@"; }
  function command {
    if [[ "$1" == codex ]]; then shift; __persona_source_codex "$@"; else builtin command "$@"; fi
  }
  if ! builtin alias codex >/dev/null 2>&1 && ! builtin typeset -f codex >/dev/null 2>&1; then
    function codex { __persona_source_codex "$@"; }
  fi
fi
`

func (n *Node) spawnCodex(id, cwd, launcher string, resume bool, options ...modelExecution) (*assistantProc, error) {
	return n.spawnCodexWithMode(id, cwd, launcher, resume, "", options...)
}

func (n *Node) codexAssistantCommand(shell, launcher string, args []string) *exec.Cmd {
	return exec.Command(shell, slices.Concat([]string{"-ic", n.codexScript(launcher), "persona"}, args, []string{"app-server"})...)
}

func (n *Node) spawnCodexWithMode(id, cwd, launcher string, resume bool, mode string, options ...modelExecution) (*assistantProc, error) {
	execution := executionOption(options)
	if err := n.checkExecution(cmp.Or(execution.StartupContext, context.Background()), launcher, "codex", execution); err != nil {
		return nil, err
	}
	if err := n.prepareAssistantCwd(cwd, execution.Strict); err != nil {
		return nil, err
	}
	root, memDir := n.codexDirs(cwd)
	key := "proc-" + randHex(8)
	shell, err := interactiveShell()
	if err != nil {
		return nil, err
	}
	compaction := n.assistantCompactionPolicy(launcher, cwd, "", execution)
	legacyLimit := compaction.codexLimit()
	if execution.ContextBinding != nil && execution.ContextBinding.Policy.AutoCompactTokens != nil {
		legacyLimit = 0
	}
	args, personaMCPOnly := n.codexAssistantArgs(key, n.dir, legacyLimit)
	args = append(args, skillscope.ForAssistant(n.nativeHarness("codex").SkillScope(), skillscope.Layout{Home: n.home, Cwd: root, Getenv: os.Getenv}).Args...)
	if instructions := n.assistantCompactInstructions(id); instructions != "" {
		args = append(args, codexCompactPromptArgs(instructions)...)
	}
	cmd := n.codexAssistantCommand(shell, launcher, args)
	cmd.Dir = root
	cmd.Env = identity.Environment(os.Environ(), "PERSONA_ASSISTANT=1")
	gateEnv, releaseGates, nameGates := n.assistantLarkEnvNamed(cwd, id) // its addresses at the gate proxy go with the process
	started := false
	defer func() {
		if !started {
			releaseGates()
		}
	}()
	cmd.Env = identity.Environment(cmd.Env, gateEnv...)
	cmd.Env = identity.Environment(cmd.Env, modelSourceEnvironment(sourceSession(assistantModelSource(execution), id), n.bin)...)
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	msysCmdLine(cmd)
	pipes, err := assistantrt.OpenProcessPipes(cmd, false)
	if err != nil {
		return nil, err
	}
	instructions := instructionsDigest(cwd, "codex")
	if err := pipes.Start(nil); err != nil {
		return nil, fmt.Errorf("start %s: %w", launcher, err)
	}
	started = true
	p := &assistantProc{id: id, agent: "codex", launcher: launcher, cwd: cwd, cmd: cmd, stdin: pipes.Stdin, exited: make(chan struct{}),
		born: time.Now(), lastActive: time.Now(), model: execution, fingerprint: n.executionFingerprint(launcher, execution),
		processFingerprint: n.codexProcessFingerprint(launcher, execution),
		instructions:       instructions, personaMCPOnly: personaMCPOnly, origin: execution.Origin}
	c := &codexConn{n: n, p: p, key: key, memDir: memDir, asks: map[string]context.CancelFunc{}, files: map[string][]string{},
		nameGates: nameGates}
	p.cx = c
	n.mu.Lock()
	n.akeys[key] = p
	n.mu.Unlock()
	go logLines(pipes.Stderr, func(l string) {
		if strings.Contains(l, "ERROR") && !strings.Contains(l, "unrecognized configuration") {
			n.logger.Printf("assistant codex %s: %s", key, redact.Text(l, "***"))
		}
	})
	liveAssistants.Track(p)
	go c.read(pipes.Stdout)
	liveAssistants.WatchExit(p, cmd, p.exited, func() {
		releaseGates()
		c.mu.Lock()
		c.rpcWire().Stop()
		for _, cancel := range c.asks {
			cancel()
		}
		c.mu.Unlock()
	}, func() {
		if n.keeper != nil {
			n.keeper.forget(p)
		}
		n := p.ownerOr(n)
		n.mu.Lock()
		delete(n.akeys, key)
		var recovery *assistantTurnRecovery
		if p.id != "" && n.procs[p.id] == p {
			delete(n.procs, p.id)
			recovery = n.recoveries[p.id] // do not confuse a replaced process's late exit with the current one
		}
		n.mu.Unlock()
		if p.id == "" {
			return
		}
		if recovery != nil {
			n.finishAssistantRecoveryOnExit(p, recovery)
			return
		}
		n.emitDelta(p.id, "")
		n.notifySessions()
	})

	ctx, cancel := context.WithTimeout(context.Background(), codexStartTimeout)
	defer cancel()
	if err := c.start(ctx, id, root, resume, mode); err != nil {
		p.stop()
		return nil, fmt.Errorf("%s（codex app-server）没有启动起来: %w", launcher, err)
	}
	if !n.keepAssistant(p) {
		p.stop()
		return nil, errConnectionEnded
	}
	return p, nil
}

// codexDirs is the workspace and the memory directory (made if missing) as Codex gets them, symlinks resolved: both
// are writable roots, and its macOS sandbox refuses one with a symlink in it (~/.persona → .persona, a ~/.claude kept in
// dotfiles), turning every command down before it runs. Only Codex sees the real paths; the session keeps its cwd.
func (n *Node) codexDirs(cwd string) (root, memDir string) {
	memDir = n.memoryForUse(cwd)
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		n.logger.Printf("assistant codex: memory dir: %v", err)
	}
	return n.realDir(cwd), n.realDir(memDir)
}

func (n *Node) realDir(dir string) string {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		n.logger.Printf("assistant codex: resolve %s: %v", dir, err)
		return dir
	}
	return real
}

// Codex uses this prompt for both manual and automatic compaction; JSON strings are valid TOML basic strings.
func codexCompactPromptArgs(instructions string) []string {
	raw, _ := json.Marshal(instructions)
	return []string{"-c", "compact_prompt=" + string(raw)}
}
