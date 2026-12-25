package node

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
)

// A purpose's or tier's effort reaches a new Codex as `-c model_reasoning_effort=<effort>` (control.go), but any -c
// keeps a 0.163+ Codex off the shared app-server: it runs one of its own in the pane (codexConfigFlags), so Persona
// gets only the terminal route, and Codex starts up with the pane's environment instead of the daemon's. Where only
// the daemon had the proxy Codex needs, such a start failed before its first turn ("workspace routing discovery timed
// out", #4860). An effort already configured is therefore left out.

// codexOwnEffort is e without an effort the Codex that argv starts in cwd already runs (codexEffortInherited).
func (n *Node) codexOwnEffort(ctx context.Context, argv, pane []string, cwd string, e modelExecution) modelExecution {
	if e.Effort != "" && n.codexEffortInherited(ctx, argv, pane, cwd, e.Effort) {
		e.Effort = ""
	}
	return e
}

// codexEffortInherited: the Codex that argv starts in cwd already runs at effort without the flag. True only when sure:
//   - argv runs codex itself (not a managed launcher), changes no home or shell lookup settings, and would join the shared
//     app-server (no own-process flag, no --remote); a bare codex is not a shell function (#4876);
//   - the codex the pane's shell finds (pane holds the engine's pane variables) is the Codex CLI, not a wrapper script
//     that may set its own CODEX_HOME or profile (codexCLIExecutable);
//   - this node's Codex home sets effort at the top level of config.toml, selects no profile and keeps Codex's own
//     project markers;
//   - no project .codex/config.toml Codex may read for cwd names an effort or a profile.
//
// Between the user's file and a -c override, Codex has only the profile and project layers; its managed layers come
// after both and apply either way (codex-rs config_layer_source.rs).
func (n *Node) codexEffortInherited(ctx context.Context, argv, pane []string, cwd, effort string) bool {
	words, ok := codexprofile.EffortCommand(argv)
	if !ok || !codexprofile.MatchesInheritedEffort(n.codexConfigPath(), n.codexHome(), cwd, effort) {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	exe := words[0]
	if exe == "codex" {
		// codex-start preserves a same-name shell function. Its flags are not in argv and may select another effort.
		// Otherwise its shell runs the first codex on its PATH, which the pane's rc files may change.
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, codexStartShellProgram(), "-ic", codexprofile.UnshadowedExecutableProbe)
		cmd.Dir = cwd
		cmd.Env = append(append(cmd.Environ(), pane...), argv[:len(argv)-len(words)]...)
		killGroupOnCancel(cmd)
		out, err := cmd.Output()
		if err != nil {
			return false
		}
		var known bool
		exe, known = codexprofile.UnshadowedExecutable(out)
		if !known {
			return false
		}
	}
	if !filepath.IsAbs(exe) {
		exe = filepath.Join(cwd, exe)
	}
	return codex.CLIExecutable(exe)
}

// codexPaneEnv is what a pane of launch's engine holds before its shell reads the rc files, which may choose another
// codex by it: herdr's pane variables and the HERDR_AGENT codex-start runs with.
func codexPaneEnv(launch host.Launcher) []string {
	if _, ok := launch.(*herdrHost); !ok {
		return nil
	}
	return []string{"HERDR_ENV=1", "TERM_PROGRAM=herdr", herdrAgentEnv + "=" + herdrAgentFor(launch, "codex")}
}
