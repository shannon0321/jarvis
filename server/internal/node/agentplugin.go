package node

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/claudeplugin"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
	"github.com/shannon0321/jarvis/server/internal/node/harness/skillscope"
	"github.com/shannon0321/jarvis/server/internal/node/harness/slashcommands"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
)

// The agents Persona starts get Persona's skills (persona-office, #1300) as a plugin in the node's own directory,
// loaded for that session only (claude --plugin-dir), like its --settings and --mcp-config: nothing goes into the
// machine's Claude or Codex skills, so sessions the user starts themselves are left as they are. The assistant gets
// them in its directory instead (assistantskills.Sync), which its Claude starts load the same way.

// pluginMinVersion is the first Claude Code taken to know --plugin-dir: an older one would refuse to start over it,
// so it starts without the skills.
var pluginMinVersion = [3]int{2, 1, 0}

func (n *Node) pluginDir() string { return filepath.Join(n.dir, "agent-plugin") }

// The office skill's script runs without a card on the phone: the start allows exactly `sh <its script> …`, at the
// absolute path the node itself wrote it to (--allowedTools: Claude Code's own rule, for that session only, added to
// whatever settings the launcher brings). Not a pattern: `*/persona-office/scripts/office.sh` would also let through a
// script of that name the agent wrote in its own directory (acceptEdits writes there without asking) — tested, it ran
// (#1300). Nor the skill's allowed-tools: that makes starting the skill itself a permission request, and a static
// SKILL.md cannot name the node's path. Claude Code splits `a; b` and `a && b` and asks for every part, and does not
// write under .claude/ without asking, so the assistant's copy cannot be changed behind the rule either.
func officeRule(script string) string { return "Bash(sh " + script + " *)" }

func (n *Node) agentOfficeScript() string {
	return filepath.Join(n.pluginDir(), "skills", "persona-office", "scripts", "office.sh")
}

// agentAllowedTools is the --allowedTools of a Claude Agent Persona starts or resumes (claudeCommandLine): its own
// Persona tools (assistantwire.AgentOwnTools, #4966) under the one name the node's mcp.json registers them by, and with
// the plugin the office skill's script. Like the office rule it is Claude Code's own rule for that process only:
// sessions the user starts themselves, the machine's Claude settings and every other tool or MCP server are left as
// they are, and a deny rule of the user's still wins. The phone's tools, the connectors' and dispatch keep their card.
func (n *Node) agentAllowedTools(plugins bool) string {
	tools := compat.MCPAllowedToolNames(assistantwire.AgentOwnTools, false)
	if plugins {
		tools = append(tools, officeRule(n.agentOfficeScript()))
	}
	return strings.Join(tools, ",")
}

// assistantTools are the assistant's --allowedTools: Persona's tools, and its copy of the office skill's script.
func (n *Node) assistantTools(legacyMCP bool) string {
	tools := assistantAllowedTools
	if legacyMCP {
		tools += ",mcp__" + compat.MCPServer
	}
	return tools + "," + officeRule(n.assistantOfficeScript())
}

func (n *Node) assistantOfficeScript() string {
	return filepath.Join(identity.AssistantDir(n.home), ".claude", "skills", "persona-office", "scripts", "office.sh")
}

// assistantSkillsPlugin is the --plugin-dir with the assistant's skills in cwd, which it makes a plugin. "" in a folder
// that is not the assistant's, for a claude that loads no plugins, and while a setting has a switch, a rule or a policy on
// skills: a plugin's take no switch, so that conversation keeps what Claude Code finds by itself.
func (n *Node) assistantSkillsPlugin(ctx context.Context, launcher, profile, cwd string) string {
	if !n.assistantDirectoryPrepared(cwd) || !n.claudeLoadsPlugins(ctx) {
		return ""
	}
	dir := filepath.Join(cwd, ".claude", "skills")
	profile = cmp.Or(profile, filepath.Join(n.home, ".claude"))
	settings, err := n.launcherSkillSettings(ctx, launcher, profile, cwd)
	if err != nil {
		return ""
	}
	switches, err := claudeSkillSwitches(profile, cwd, settings...)
	if err != nil || slices.ContainsFunc(skillscope.Names(dir), func(name string) bool { return cmp.Or(switches[name], "on") != "on" }) {
		return ""
	}
	if err := assistantskills.WriteClaudePlugin(dir); err != nil {
		n.logf("assistant skills: %v", err)
		return ""
	}
	return dir
}

// claudeLoadsPlugins says whether this machine's claude takes --plugin-dir; not when its version is not known.
func (n *Node) claudeLoadsPlugins(ctx context.Context) bool {
	if recovery, _ := assistantRecoveryOf(ctx); recovery != nil {
		return claudeplugin.VersionAtLeast(n.claudeV.peek(), pluginMinVersion)
	}
	return claudeplugin.VersionAtLeast(n.claudeV.get(ctx), pluginMinVersion)
}

// claudeVersionCache keeps Claude's version as a start or a question last said it, in file over the node's restarts. The
// question runs claude in the login shell, behind whatever launcher it has there, and can take longer than a short wait;
// a claude of no known version starts without Persona's plugins. So a start waits for it only while none is known (and
// never holds the lock across the shell call or past a runner's wait), an unanswered question takes nothing back, and a
// missing claude clears the cached version and file.
type claudeVersionCache struct {
	mu      sync.Mutex
	file    string // "" for memory only
	v       string
	at      time.Time
	done    chan struct{} // non-nil while one question is out; closed when answered
	started time.Time
}

// claudeVersionFor is how long a version is not asked for again.
const claudeVersionFor = 10 * time.Minute

// claudeVersionWait is how long a cold start with no known version waits for the first answer before letting the start go
// on while the question finishes in the background: shorter than a runner's 30 s wait on the node.
var claudeVersionWait = 25 * time.Second

// claudeVersionProbe is how the version is asked (tests replace it).
var claudeVersionProbe = claudeProbe

func (c *claudeVersionCache) set(v string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.known()
	c.keep(v)
	return v
}

func (c *claudeVersionCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearLocked()
}

func (c *claudeVersionCache) peek() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.known()
}

func (c *claudeVersionCache) get(ctx context.Context) string {
	c.mu.Lock()
	v := c.known()
	if !c.at.IsZero() && time.Since(c.at) <= claudeVersionFor {
		c.mu.Unlock()
		return v
	}
	wait := c.done
	if wait == nil {
		wait = make(chan struct{})
		c.done = wait
		c.started = time.Now()
		ask := claudeVersionProbe
		probeCtx := context.WithoutCancel(ctx)
		go func() {
			said, missing := ask(probeCtx)
			c.mu.Lock()
			c.done = nil
			switch {
			case said != "":
				c.keep(said)
			case missing:
				c.clearLocked()
			default:
				c.keep(c.v)
			}
			c.mu.Unlock()
			close(wait)
		}()
	}
	started := c.started
	c.mu.Unlock()
	if v != "" {
		return v
	}
	remaining := claudeVersionWait - time.Since(started)
	if remaining <= 0 {
		return c.peek()
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-wait:
	case <-ctx.Done():
	case <-timer.C:
	}
	return c.peek()
}

// known, keep and clearLocked read, write and remove the version for one that holds mu.
func (c *claudeVersionCache) known() string {
	if c.at.IsZero() && c.v == "" && c.file != "" {
		said, _ := os.ReadFile(c.file)
		c.v = parseClaudeVersion(string(said))
	}
	return c.v
}

func (c *claudeVersionCache) keep(v string) {
	if v != "" && v != c.v && c.file != "" {
		_ = managerconf.WriteFileAtomic(c.file, []byte(v), 0o600) // asked again after the next restart, then
	}
	c.v, c.at = v, time.Now()
}

func (c *claudeVersionCache) clearLocked() {
	if c.file != "" {
		_ = os.Remove(c.file)
	}
	c.v, c.at = "", time.Now()
}

// claudeSkillProfile resolves the same launcher boundary for plugin creation,
// discovery and delivery. A private launch policy takes precedence over shell defaults.
func (n *Node) claudeSkillProfile(ctx context.Context, launcher, profile string) (string, error) {
	dir, err := launchpolicy.ClaudeDirectory(n.dir, launcher)
	if err != nil || dir != "" {
		return dir, err
	}
	probe, err := n.keptProbe(ctx, launcher)
	if err != nil && !errors.Is(err, errProbeUnseen) {
		return "", err
	}
	return claudeprofile.SkillDirectory(n.home, launcher, profile, probe.Env, n.claudeStartDir.Load(), n.defaultClaudeDir()), nil
}

// claudeAgentSkills is shared by the picker and the worker. Only personal
// profiles share user skills. Main's own files stay private through links.
func (n *Node) claudeAgentSkills(ctx context.Context, t slashcommands.Target, plugin bool) ([]assistantskills.Entry, error) {
	settings, err := n.launcherSkillSettings(ctx, t.Launcher, t.Profile, t.Cwd)
	if err != nil {
		return nil, err
	}
	switches, err := claudeSkillSwitches(t.Profile, t.Cwd, settings...)
	if err != nil {
		return nil, err
	}
	roots := []assistantskills.Root{{Path: filepath.Join(t.Profile, "skills"), Source: "user"}}
	if pathutil.Real(t.Profile) == pathutil.Real(n.userClaudeDir()) {
		roots = append(roots, assistantskills.Root{Path: assistantskills.UserDir(), Source: "user"})
	}
	if !plugin {
		roots = append(slashcommands.ClaudeProjectRoots(t.Cwd, n.home), roots...)
	}
	entries, err := assistantskills.LocalCatalog(roots)
	if err != nil {
		return nil, err
	}
	main := pathutil.Real(identity.AssistantDir(n.home))
	entries = slices.DeleteFunc(entries, func(e assistantskills.Entry) bool {
		mode := cmp.Or(switches[e.Name], "on")
		return pathutil.Within(main, e.Path) || mode == "off" || plugin && (mode != "on" || !assistantskills.ValidName(e.Name))
	})
	return dedupeSkillsByName(entries), nil
}

func (n *Node) agentPluginSkills(ctx context.Context, launcher, cwd string) map[string]string {
	profile, err := n.claudeSkillProfile(ctx, launcher, "")
	if err != nil || pathutil.Real(profile) != pathutil.Real(n.userClaudeDir()) {
		return nil
	}
	probe, _ := n.keptProbe(ctx, launcher)
	if slices.Contains(probe.Args, "--disable-slash-commands") {
		return nil
	}
	entries, err := n.claudeAgentSkills(ctx, slashcommands.Target{Launcher: launcher, Cwd: cwd, Profile: profile}, true)
	if err != nil {
		return nil
	}
	files := make(map[string]string, len(entries))
	for _, entry := range entries {
		files[entry.Name] = entry.Path
	}
	return files
}
