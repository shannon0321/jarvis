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
	"github.com/shannon0321/jarvis/server/internal/launcherdiag"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// The readiness probe's check ("Try it") asks launchers.check with
// assistant_turn: a launcher that the assistant's own engine runs then answers the one word as in a turn of the
// conversation (assistant_start.go, assistant_codex_spawn.go), so the check meets what the chat meets. The plain check
// said the launcher's default model
// answered in the login shell's profile, with no tools, while the chat ran another model in its own profile with
// Persona's tools and tool search, and failed (#10365). It keeps what makes it a check: the one-word prompt, one turn, nothing saved, no
// hooks, an empty directory. Settings › Models' "Test" and the launcher health checks never ask for it.

// launcherCheckOpts is what launchers.check asks for besides the launcher.
type launcherCheckOpts struct {
	model string // --model; "" the launcher's default
	// assistantTurn: shaped as an assistant turn of conversation; effort and configDir count only with it.
	assistantTurn bool
	effort        string
	conversation  string // the assistant conversation whose profile the check runs in
	configDir     string // the profile when the conversation has none recorded: the main chat's for new conversations
	configured    bool   // hub.json names this launcher (runnableLauncher)
	agentType     string // hub.json's word for the CLI it starts
}

// assistantTurnCheck runs the check as the assistant's engine for the CLI agent runs a turn; ran is false when it has
// none, and the launcher's driver is asked.
func (n *Node) assistantTurnCheck(ctx context.Context, name, agent, dir, prompt string, o launcherCheckOpts) (check proto.LauncherCheck, ran bool) {
	ctx, cancel := context.WithTimeout(ctx, launcherCheckTimeout)
	defer cancel()
	var cmd *exec.Cmd
	var err error
	claude := false
	switch harness.BuiltinStartRoute(agent) {
	case harness.StartClaude:
		claude = true
		var turn assistantCheck
		if turn, err = n.assistantCheckFor(ctx, name, o, dir); err == nil {
			defer turn.cleanup()
			cmd, err = n.claudeTurnCheckCmd(ctx, name, dir, prompt, o.model, turn)
		}
	case harness.StartCodex:
		args := []string{"exec", "--ephemeral", "--skip-git-repo-check", prompt}
		if o.model != "" {
			args = append(args, "--model", o.model)
		}
		if cmd, err = n.codexCmd(ctx, name, args...); err == nil {
			cmd.Env = append(cmd.Environ(), modelSourceEnvironment(modelhttp.Source{Role: "background"}, n.bin)...)
		}
	default:
		return proto.LauncherCheck{}, false
	}
	if err != nil {
		return proto.LauncherCheck{Agent: agent, Error: err.Error()}, true
	}
	cmd.Dir = dir
	start := time.Now()
	out, err := cmd.CombinedOutput()
	check = readTurnCheck(ctx, strings.TrimSpace(string(out)), err, claude)
	check.Agent, check.AssistantTurn, check.Millis = agent, claude, cmp.Or(check.Millis, int(time.Since(start).Milliseconds()))
	return check, true
}

// claudeTurnCheckCmd is Claude Code's one turn, as turn has it. No hooks: the check is no session of the user's, and
// Persona's own hooks can hold it past the timeout (#3412). claudeSettings merges this with what the launcher needs from
// --settings: a managed launcher's env (else the user's global settings env, another gateway, would win), an alias's own
// --settings (Claude Code reads only the last one).
func (n *Node) claudeTurnCheckCmd(ctx context.Context, name, dir, prompt, model string, turn assistantCheck) (*exec.Cmd, error) {
	ours, err := writeTempFile(dir, "check-settings.json", `{"disableAllHooks":true}`)
	if err != nil {
		return nil, err
	}
	settings, err := turn.withSettings(n.claudeSettings(ctx, name, ours, dir, turn.configPath), dir, n.home)
	if err != nil {
		return nil, err
	}
	if settings, err = n.sourceClaudeSettings(ctx, name, dir, settings, "", modelhttp.Source{Role: "background"}); err != nil {
		return nil, err
	}
	args := []string{"-p", prompt, "--output-format", "json", "--max-turns", "1", "--no-session-persistence"}
	if model = n.claudeModelArg(name, model); model != "" { // what a start of it passes (#10365)
		args = append(args, "--model", model)
	}
	cmd, err := n.launcherCmd(ctx, name, claudeprofile.ShellSetup(turn.configDir, scriptPath), slices.Concat(args, turn.args, []string{"--settings", settings})...)
	if err == nil {
		cmd.Env = turn.env
	}
	return cmd, err
}

// readTurnCheck reads what such a run printed, text, and how it ended, err.
func readTurnCheck(ctx context.Context, text string, err error, claude bool) (res proto.LauncherCheck) {
	if ctx.Err() != nil {
		// What it printed before the time ran out usually names the cause (an upstream 401 or 402, a proxy that
		// refuses, a host that does not resolve); with nothing printed, how the command ended (#5951).
		res.Kind = launcherdiag.Timeout
		res.Error = fmt.Sprintf("%d 秒内没有回答", int(launcherCheckTimeout.Seconds()))
		if tail := checkOutput(text); tail != "" {
			res.Error += "；最后的输出：" + tail
		} else if err != nil {
			res.Error += "；" + clipText(redactCheck(err.Error()), 200)
		}
		return res
	}
	if r, ok := claudeResult(text); claude && ok {
		res.Model, res.Answer, res.Millis = r.model, clipText(textfmt.StripTerminalEscapes(r.result), 200), r.millis
		switch {
		case r.subtype == "error_max_turns":
			// The model answered with a tool call, which the one turn allowed did not run: the request went through.
			res.OK, res.Answer = true, ""
		case !r.isError:
			res.OK = true
		default:
			res.Error = clipText(redactCheck(textfmt.LauncherErrorSummary(r.result, 400)), 400)
			// A result that is only its kind (error_during_execution…) says nothing of why; what claude printed
			// besides its result line often does.
			if tail := checkOutput(withoutResultLines(text)); r.bare && tail != "" {
				res.Error += "；" + tail
			}
		}
		return res
	}
	if !claude && err == nil && text != "" {
		lines := strings.Split(textfmt.StripTerminalEscapes(text), "\n")
		res.OK, res.Answer = true, clipText(lines[len(lines)-1], 200)
		return res
	}
	res.Error = checkOutput(text)
	if res.Error == "" && err != nil {
		res.Error = clipText(redactCheck(err.Error()), 400)
	}
	res.Kind = launcherdiag.OfRun(err, false) // the shell's own status: a launcher it cannot find
	return res
}

// assistantCheckToolSearch is the tool search an assistant turn on launcher/model starts with: the start's own
// decision (assistantToolSearch), with the endpoint read as the start reads it from the check's directory and profile
// (selected, a profile name as assistantProfileSelection gives it). model is the one asked for, before claudeModelArg:
// a refusal is remembered by the start's.
var assistantCheckToolSearch = func(n *Node, launcher, model, dir, selected string) toolSearchStart {
	return n.assistantToolSearch(launcher, model, n.assistantCompactionPolicy(launcher, dir, "", modelExecution{Model: model, ConfigDir: selected}))
}

// assistantCheck is how the assistant runs a turn on a Claude Code launcher.
type assistantCheck struct {
	args       []string // after --model: the effort and Persona's MCP server with the chat's tool flags
	env        []string // the process's environment
	configDir  string   // CLAUDE_CONFIG_DIR, "" for Claude Code's default
	configPath string   // the profile's directory, for the managed settings merge
	// toolSearchOff: the start would write ENABLE_TOOL_SEARCH=false into its settings (toolSearchStart.forceOff), over
	// the provider's and the launcher's own value; withSettings does the same to the check's.
	toolSearchOff bool
	done          func()
}

// assistantCheckFor is the assistant-turn shape of a check of launcher with o's model in dir.
func (n *Node) assistantCheckFor(ctx context.Context, launcher string, o launcherCheckOpts, dir string) (assistantCheck, error) {
	selected := n.checkProfile(ctx, launcher, o.conversation, o.configDir)
	c := assistantCheck{configDir: n.assistantConfigDir(launcher, selected), configPath: n.assistantConfigPath(selected)}
	if o.effort != "" && o.effort != effortAuto && n.validAssistantModes(ctx, launcher, "", o.effort) == nil {
		c.args = []string{"--effort", o.effort} // one the chat could not run is left to the model's default
	}
	// Its personad mcp names the check's directory, no conversation of the assistant's: the node answers its tool
	// list as an Agent's, which loads every Persona tool, while Claude Code still defers its own built-ins.
	flags := personaMCPOnly(n.claudeAssistantMCPAndTools(filepath.Base(dir), dir, !n.hubSupportsPersonaContracts(), ""))
	flags, cleanup, err := assistantCLIMCPFlags(flags)
	if err != nil {
		return assistantCheck{}, err
	}
	c.done = cleanup
	c.args = append(c.args, flags...)
	env := []string{"PERSONA_ASSISTANT=1"}
	toolSearch := assistantCheckToolSearch(n, launcher, o.model, dir, selected)
	if toolSearch.env != "" {
		env = append(env, toolSearchEnv+"="+toolSearch.env)
	}
	c.toolSearchOff = toolSearch.forceOff
	// As the start: a value the node inherited never reaches claude.
	c.env = n.claudeProcessEnv(identity.Environment(shellcmd.WithoutEnv(os.Environ(), []string{toolSearchEnv}), env...), c.configDir)
	return c, nil
}

// withSettings is the check's --settings (path, what claudeSettings gave) as the start's are: with tool search forced
// off, ENABLE_TOOL_SEARCH=false over the env the provider or the launcher merged in (assistantCompactionSettings does
// the same), else path. The copy goes in the check's directory (dir), which goes with it.
func (c assistantCheck) withSettings(path, dir, home string) (string, error) {
	if !c.toolSearchOff {
		return path, nil
	}
	s, err := claudeprofile.ReadLauncherSettings(path, dir, home)
	if err != nil {
		return "", err
	}
	env, _ := s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	env[toolSearchEnv] = "false"
	s["env"] = env
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	out := filepath.Join(dir, "check-settings-tools.json")
	return out, os.WriteFile(out, b, 0o600)
}

// checkProfile is the profile an assistant-turn check of launcher runs in, as assistantProfileSelection would choose it
// but only read: the conversation's recorded profile (its running process's), else the one asked for, else the
// launcher's own, else Persona's for the launcher. Nothing is created or saved.
func (n *Node) checkProfile(ctx context.Context, launcher, conversation, asked string) string {
	if n.sessionScope != nil {
		return n.sessionScope.claude
	}
	selected := ""
	if conversation != "" {
		if st, ok := n.state.Get(conversation); ok {
			selected = st.ConfigDir
		}
		n.mu.Lock()
		p := n.procs[conversation]
		n.mu.Unlock()
		if selected == "" && p != nil {
			p.mu.Lock()
			selected = p.model.ConfigDir
			p.mu.Unlock()
		}
	}
	if selected == "" {
		selected = asked
	}
	if selected == "legacy" {
		selected = n.legacyAssistantProfile(ctx, launcher)
	}
	if selected == "" {
		selected = n.assistantLauncherProfile(ctx, launcher)
	}
	if selected == "" {
		root := n.dir
		if root == "" {
			root = identity.DataDir(n.home)
		}
		selected = filepath.Join(root, "profiles", launcher)
	}
	if selected == "default" {
		return selected
	}
	return filepath.Clean(proto.ExpandHome(selected, n.home))
}

// personaMCPOnly narrows a conversation's MCP and tool flags (claudeAssistantMCPAndTools) to Persona's own server,
// with --strict-mcp-config: the extensions' servers may be slow to start or act as they start, which a check must not
// wait for or set off. The tool flags stay the chat's.
func personaMCPOnly(flags []string) []string {
	out := slices.Clone(flags)
	if i := slices.Index(out, "--mcp-config"); i >= 0 && i+1 < len(out) {
		var cfg struct {
			Servers map[string]json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal([]byte(out[i+1]), &cfg) == nil {
			for name := range cfg.Servers {
				if !compat.IsMCPServer(name) {
					delete(cfg.Servers, name)
				}
			}
			if b, err := json.Marshal(map[string]any{"mcpServers": cfg.Servers}); err == nil {
				out[i+1] = string(b)
			}
		}
	}
	if !slices.Contains(out, "--strict-mcp-config") {
		out = append(out, "--strict-mcp-config")
	}
	return out
}

func (c assistantCheck) cleanup() {
	if c.done != nil {
		c.done()
	}
}
