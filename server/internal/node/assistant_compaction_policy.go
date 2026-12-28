package node

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/shellcmd"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/skillscope"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// assistantCompaction is what a conversation's launcher declares about compaction (#3066). Persona sets no target of
// its own but one: the main conversation on a managed launcher is held to the manager's assistant.main_compact_window
// (#7314) when the launcher declares a larger window. What is not declared is left to the agent, Claude Code by the
// model's own window, Codex by its model's default.
type assistantCompaction struct {
	// window: the declared automatic compaction window (CLAUDE_CODE_AUTO_COMPACT_WINDOW, a managed launcher's
	// CompactWindow); capacity: the declared context window (CLAUDE_CODE_MAX_CONTEXT_TOKENS, MaxContext, the provider
	// model's ContextWindow, Codex's model_context_window). 0: not declared.
	window, capacity int
	// pin: Persona writes them for the start. Only a managed launcher: its environment is Persona's, and an assistant
	// start leaves its compact window out of the launch (perStartEnv). Any other launcher's own environment, settings
	// and the user's settings reach the agent as they are, so nothing is written over them.
	pin         bool
	ownSettings string
	// profile: the conversation's Claude config directory as the policy resolves it, "" for none (assistantUserSetup).
	profile string
	// endpoint: the ANTHROPIC_BASE_URL a Claude start's requests go to, "" Anthropic's own API, as the layers below give
	// it (claudeEndpoint); endpointKnown: they could tell (a managed provider, a launcher the probe saw); ownToolSearch:
	// the launcher sets ENABLE_TOOL_SEARCH itself. toolSearchOff: the start writes ENABLE_TOOL_SEARCH=false into its
	// settings (toolSearchFor's forceOff, #10365).
	endpoint                     string
	endpointKnown, ownToolSearch bool
	toolSearchOff                bool
	// skills: the conversation's --plugin-dir with the assistant's skills, "" for none (assistantSkillsPlugin).
	skills string
}

// codexLimit is the model_auto_compact_token_limit a Codex start passes: a managed launcher's declared window (the main
// conversation's capped, capMain), else none (the launcher's own -c and config.toml reach Codex as they are).
func (c assistantCompaction) codexLimit() int {
	if !c.pin {
		return 0
	}
	return c.window
}

// declared is the window the launcher holds the conversation to, 0 when it declares none.
func (c assistantCompaction) declared() int { return harness.SmallerCapacity(c.window, c.capacity) }

func contextLimit(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	if n < 0 {
		return 0
	}
	return n
}

func providerCapacity(l proto.ManagedLauncher, model string) int {
	if model == "" {
		model = l.Model
	}
	pm, _ := claudeprofile.ProviderModel(l, model)
	capacity := harness.SmallerCapacity(pm.ContextWindow, l.MaxContext)
	for _, kv := range shellcmd.EnvAssignments(l.Env) {
		if kv[0] == "CLAUDE_CODE_MAX_CONTEXT_TOKENS" {
			capacity = harness.SmallerCapacity(capacity, contextLimit(kv[1]))
		}
	}
	return harness.SmallerCapacity(capacity, codexCapacity(l.Args))
}

var codexContextLimit = lazyre.New(`(?m)^\s*model_context_window\s*=\s*([0-9][0-9_]*)\s*(?:#.*)?$`)

func codexCapacity(args []string) int {
	capacity := 0
	for i, arg := range args {
		if (arg == "-c" || arg == "--config") && i+1 < len(args) {
			arg = args[i+1]
		} else if v, ok := strings.CutPrefix(arg, "--config="); ok {
			arg = v
		}
		for _, m := range codexContextLimit.FindAllStringSubmatch(arg, -1) {
			capacity = harness.SmallerCapacity(capacity, contextLimit(strings.ReplaceAll(m[1], "_", "")))
		}
	}
	return capacity
}

// settingsCompaction is what a Claude settings file's env declares: the auto-compact window and the context window.
func settingsCompaction(arg, cwd, home string) (window, capacity int) {
	if arg == "" {
		return 0, 0
	}
	s, err := claudeprofile.ReadLauncherSettings(arg, cwd, home)
	if err != nil {
		return 0, 0
	}
	env, _ := s["env"].(map[string]any)
	value := func(k string) int {
		switch v := env[k].(type) {
		case string:
			return contextLimit(v)
		case float64:
			return max(int(v), 0)
		}
		return 0
	}
	return value("CLAUDE_CODE_AUTO_COMPACT_WINDOW"), value("CLAUDE_CODE_MAX_CONTEXT_TOKENS")
}

// assistantCompactionPolicy is what launcher declares about compaction for a conversation in cwd (settings: Persona's
// own settings file for the start), the same for the main conversation and every other (#3066), but for the main
// conversation's cap (capMain). Several declarations of one value: the smallest counts (the conservative reading where
// a profile, the environment and settings disagree).
func (n *Node) assistantCompactionPolicy(launcher, cwd, settings string, execution modelExecution) assistantCompaction {
	var c assistantCompaction
	declare := func(window, capacity int) {
		c.window, c.capacity = harness.SmallerCapacity(c.window, window), harness.SmallerCapacity(c.capacity, capacity)
	}
	ctx := cmp.Or(execution.StartupContext, context.Background())
	agent, _ := n.assistantAgent(ctx, launcher)
	appServer := harness.BuiltinStartRoute(agent) == harness.StartCodex
	configDir, codexHome := os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("CODEX_HOME")
	if execution.ConfigDir != "" {
		configDir = n.assistantConfigPath(execution.ConfigDir)
	} else if dir := n.claudeStartDir.Load(); dir != nil && *dir != "" {
		configDir = proto.ExpandHome(*dir, n.home)
	}
	if l, managed := n.managedLauncher(launcher); managed {
		if b := execution.ContextBinding; b != nil && b.LegacyContext != nil {
			l.MaxContext, l.CompactWindow = b.LegacyContext.MaxContext, b.LegacyContext.CompactWindow
		}
		c.pin = true
		if appServer {
			declare(l.CompactWindow, providerCapacity(l, execution.Model))
			for _, kv := range shellcmd.EnvAssignments(l.Env) {
				if kv[0] == "CODEX_HOME" {
					codexHome = kv[1]
				}
			}
		} else {
			// What the launch itself would set (CompactWindow, else the model's window; its env last), and its settings.
			env := claudeProvider.Environment(l, execution.Model, "", true)
			declare(contextLimit(env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"]), providerCapacity(l, execution.Model))
			c.ownSettings = settingsArg(l.Args)
			declare(settingsCompaction(c.ownSettings, cwd, n.home))
			// Its gateway is pinned in the start's settings (mergeManagedSettings): no other layer moves it.
			c.endpoint, c.endpointKnown = claudeprofile.ManagedBaseURL(l), true
			for _, kv := range shellcmd.EnvAssignments(l.Env) {
				c.ownToolSearch = c.ownToolSearch || kv[0] == toolSearchEnv
			}
		}
	} else {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		p, probeErr := n.keptProbe(ctx, launcher)
		if probeErr == nil { // the probe the message's checks just read (#9097)
			declare(contextLimit(p.Env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"]), contextLimit(p.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"]))
			declare(0, codexCapacity(p.Args))
			c.ownSettings = settingsArg(p.Args)
			declare(settingsCompaction(c.ownSettings, cwd, n.home))
			if dir := p.Env["CLAUDE_CONFIG_DIR"]; dir != "" && execution.ConfigDir == "" {
				configDir = dir
			}
			if dir := p.Env["CODEX_HOME"]; dir != "" {
				codexHome = dir
			}
		}
		if !appServer {
			declare(contextLimit(os.Getenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW")), contextLimit(os.Getenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS")))
			if configDir == "" {
				configDir = filepath.Join(n.home, ".claude")
			}
			declare(settingsCompaction(filepath.Join(configDir, "settings.json"), cwd, n.home))
			for _, file := range []string{"settings.json", "settings.local.json"} {
				declare(settingsCompaction(filepath.Join(cwd, ".claude", file), cwd, n.home))
			}
			if probeErr == nil {
				c.endpoint, c.ownToolSearch = claudeEndpoint(p, c.ownSettings, configDir, cwd, n.home)
				c.endpointKnown = true
			}
		}
	}
	c.profile = configDir
	if appServer {
		if codexHome == "" {
			codexHome = n.codexHome()
		}
		if b, err := os.ReadFile(filepath.Join(codexHome, "config.toml")); err == nil {
			declare(0, codexCapacity([]string{string(b)}))
		}
	}
	declare(settingsCompaction(settings, cwd, n.home))
	if c.window > 0 && c.capacity > 0 && c.capacity < c.window {
		c.window = c.capacity // no compaction window past the context window
	}
	c.capMain(execution)
	return c
}

// claudeEndpoint is where a claude a launcher starts sends its requests (an ANTHROPIC_BASE_URL, "" Anthropic's own
// API), and whether the launcher sets ENABLE_TOOL_SEARCH itself, read as Claude Code reads them: a settings env wins
// over the process environment, the administrator's managed settings first (claudeManagedEnvLayers, above everything),
// then the launcher's --settings (own), the project's local and shared settings in cwd and the user settings of its
// config directory; then what the launcher exports (p.Env), then the shell's environment unless the launcher unset it
// (the node's own when the probe did not see it). The first layer that names the variable counts, an empty value too
// (Anthropic's own API). A value the shell has only because the node has it is not the launcher's own; a managed one
// counts as the launcher's (nothing Persona writes would win over it).
func claudeEndpoint(p Probe, own, configDir, cwd, home string) (endpoint string, ownToolSearch bool) {
	layers, shell := claudeEnvLayers(p, own, configDir, cwd, home)
	base, set := "", false
	for _, layer := range layers {
		if v, ok := layer["ANTHROPIC_BASE_URL"]; ok && !set {
			base, set = v, true
		}
		if _, ok := layer[toolSearchEnv]; ok {
			ownToolSearch = true
		}
	}
	if !set {
		base = shell["ANTHROPIC_BASE_URL"]
	}
	if v, ok := shell[toolSearchEnv]; ok && p.Shell != nil && os.Getenv(toolSearchEnv) != v {
		ownToolSearch = true
	}
	return base, ownToolSearch
}

func claudeEnvLayers(p Probe, own, configDir, cwd, home string) ([]map[string]string, map[string]string) {
	read := func(arg string) map[string]string {
		if arg == "" {
			return nil
		}
		s, err := claudeprofile.ReadLauncherSettings(arg, cwd, home)
		if err != nil {
			return nil
		}
		env, _ := s["env"].(map[string]any)
		out := map[string]string{}
		for k, v := range env {
			out[k] = fmt.Sprint(v) // a string, or a JSON true Claude Code takes as "true"
		}
		return out
	}
	var layers []map[string]string
	for _, f := range claudeManagedEnvLayers() {
		layers = append(layers, read(f))
	}
	layers = append(layers, read(own), read(filepath.Join(cwd, ".claude", "settings.local.json")),
		read(filepath.Join(cwd, ".claude", "settings.json")), read(filepath.Join(configDir, "settings.json")), p.Env)
	shell := map[string]string{}
	if p.Shell == nil {
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok {
				shell[k] = v
			}
		}
	} else {
		for k, v := range p.Shell {
			if !slices.Contains(p.Unset, k) {
				shell[k] = v
			}
		}
	}
	return layers, shell
}

// capMain holds the main conversation on a managed launcher (pin: Persona writes its values) to the window the manager
// sent with it (execution.MainCompactWindow, #7314) when the launcher declares a larger one: its compaction window, or
// its context window when it declares only that. The context window stays as declared; Claude Code compacts by the
// smaller of the two, Codex by codexLimit, and the idle threshold is 75% of it (idle). Nothing declared invents
// nothing, and 0 (another conversation, an older manager, the setting at 0) changes nothing.
func (c *assistantCompaction) capMain(execution modelExecution) {
	if limit := execution.MainCompactWindow; execution.IsMain && c.pin && limit > 0 && c.declared() > limit {
		c.window = limit
	}
}

// mainWindowOn is the window the manager sent with a main conversation's start (window) as that start on launcher
// carries it (modelExecution.MainCompactWindow): managed launchers and the Antigravity runtime apply it, so anywhere
// else it is 0, or it would change the fingerprint and restart the conversation, for
// nothing.
func (n *Node) mainWindowOn(launcher string, isMain bool, window int) int {
	if !isMain || window <= 0 {
		return 0
	}
	if _, managed := n.managedLauncher(launcher); managed {
		return window
	}
	if h := n.assistantRuntime(launcher); h != nil && h.agent() == agyAgent {
		return window
	}
	return 0
}

// env is what a start writes into the agent's environment and merged settings: only a managed launcher's declared
// values (pin), none when it declares none.
func (c assistantCompaction) env() []string {
	if !c.pin {
		return nil
	}
	var env []string
	if c.window > 0 {
		env = append(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW="+strconv.Itoa(c.window))
	}
	if c.capacity > 0 {
		env = append(env, "CLAUDE_CODE_MAX_CONTEXT_TOKENS="+strconv.Itoa(c.capacity))
	}
	return env
}

func (n *Node) assistantCompactionSettings(id, cwd, settings string, c assistantCompaction, launchEnv ...string) (string, error) {
	s := map[string]any{}
	if settings != "" {
		var err error
		s, err = claudeprofile.ReadLauncherSettings(settings, cwd, n.home)
		if err != nil {
			if !os.IsNotExist(err) {
				return "", err
			}
			s = map[string]any{}
		}
	}
	// The launcher's own --settings goes under ours. A launcher that writes it to a temporary file for each start and
	// removes it when claude exits left the probe a path that is gone by now: there is nothing of its own to merge,
	// the start goes on with ours, and the launcher writes its file again when it runs claude.
	var theirs map[string]any
	if c.ownSettings != "" {
		var err error
		if theirs, err = claudeprofile.ReadLauncherSettings(c.ownSettings, cwd, n.home); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	if theirs != nil {
		mergedEnv := map[string]any{}
		if env, ok := theirs["env"].(map[string]any); ok {
			for k, v := range env {
				mergedEnv[k] = v
			}
		}
		if env, ok := s["env"].(map[string]any); ok {
			for k, v := range env {
				mergedEnv[k] = v
			}
		}
		s = claudeprofile.MergeSettings(theirs, s)
		s["env"] = mergedEnv
	}
	env, _ := s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	for _, kv := range append(c.env(), launchEnv...) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if c.toolSearchOff { // the endpoint refused tool search: over the provider's, the launcher's and the user's (#10365)
		env[toolSearchEnv] = "false"
	}
	s["env"] = env

	// Keep the assistant's project/user instructions, data skills and auto-memory. Only the development workflows and
	// providers it does not use are hidden; bundled-skill and per-skill switches preserve explicitly enabled integrations.
	env["CLAUDE_CODE_DISABLE_BUNDLED_SKILLS"] = "1"
	plugins, _ := s["enabledPlugins"].(map[string]any)
	if plugins == nil {
		plugins = map[string]any{}
	}
	for _, name := range []string{
		"feature-dev@claude-plugins-official", "frontend-design@claude-plugins-official",
		"mattpocock-skills@claude-plugins-official", "gopls-lsp@claude-plugins-official",
		"context7@claude-plugins-official", "claude-hud@claude-hud",
	} {
		plugins[name] = false
	}
	s["enabledPlugins"] = plugins
	// The user's own skill folders go too when the node confines its assistant's skills to the project (skillscope).
	scope := skillscope.ForAssistant(n.nativeHarness("claude").SkillScope(), skillscope.Layout{Home: n.home, Cwd: cwd, ConfigDir: c.profile, Getenv: os.Getenv})
	s["skillOverrides"] = skillscope.SwitchOff(s["skillOverrides"], append([]string{"design", "doctor", "plugin-authoring", "ui-ux-pro-max"}, scope.Off...)...)
	n.assistantUserSetup(s, cwd, c.profile) // a private profile: ~/.claude's instructions out, the user's skill switches in
	if c.skills != "" {
		s["skillOverrides"] = skillscope.InPlugin(s["skillOverrides"], c.skills)
	}
	// One memory whichever profile the conversation runs in (memory_merge.go): Claude Code takes the directory from
	// --settings before the profile's own settings. A guest keeps none (guestSettingsFile turns auto memory off).
	if dir := n.conversationMemoryDir(id, cwd); dir != "" {
		s["autoMemoryDirectory"] = dir
	}

	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	dir := n.dir
	if dir == "" {
		dir = filepath.Join(n.home, ".persona")
	}
	return claudeprofile.WriteLaunchSettings(dir, "assistant-compact-"+id+".json", b)
}
