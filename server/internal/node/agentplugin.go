package node

import (
	"cmp"
	"context"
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
	"github.com/shannon0321/jarvis/server/internal/node/harness/skillscope"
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

// claudeVersionCache records Claude's version when an explicit start or check needs it.
type claudeVersionCache struct {
	mu sync.Mutex
	v  string
	at time.Time
}

const claudeVersionFor = 10 * time.Minute

// claudeVersionOf is how the version is asked (tests replace it).
var claudeVersionOf = claudeVersion

func (c *claudeVersionCache) set(v string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.v, c.at = v, time.Now()
	return v
}

func (c *claudeVersionCache) peek() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v
}

func (c *claudeVersionCache) get(ctx context.Context) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || time.Since(c.at) > claudeVersionFor {
		c.v, c.at = claudeVersionOf(ctx), time.Now()
	}
	return c.v
}
