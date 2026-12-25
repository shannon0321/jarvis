package node

import (
	"path/filepath"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"

	"github.com/shannon0321/jarvis/server/internal/identity"
)

// What of the user's own Claude Code setup reaches an assistant conversation in a private profile (#7318): one of the
// config directories Persona creates for its assistant (<data dir>/profiles/<launcher>, assistantProfileSelection).
// Every other directory, ~/.claude, the node's own default ($CLAUDE_CONFIG_DIR), the machine's claude_start_dir, a
// wrapper's CLAUDE_CONFIG_DIR or an explicit config_dir elsewhere, is one the user set up and may run plain claude in,
// so it is left as it is. Claude Code reads a private profile's settings and instructions instead of the user's,
// except in two ways:
//   - its directory below the home still has Claude Code walk up to the home and read ~/.claude as the home's project
//     .claude (#5786), so ~/.claude/CLAUDE.md and every ~/.claude/rules file, written for
//     coding Agents, came in as project instructions. They are excluded; what the assistant needs of them belongs in
//     About me, which its own instructions carry.
//   - the skills the user turned off in their own settings.json came back, as that file is not read. Only those
//     switches are carried over: the user's env, hooks, permissions and plugins stay in their profile.
// A guest's settings set their own excludes and keep no skill switches (guestSettingsFile), so none of this reaches a
// guest.

// assistantProfilesRoot is the directory Persona creates assistant profiles in (assistantProfileSelection).
func (n *Node) assistantProfilesRoot() string {
	root := n.dir
	if root == "" {
		root = identity.DataDir(n.home)
	}
	return filepath.Join(root, "profiles")
}

// userClaudeDir is the profile the user's own plain claude runs in on this machine: the machine's claude_start_dir when
// set (launcherCommandQ), else the node's own default (defaultClaudeDir).
func (n *Node) userClaudeDir() string {
	if d := n.claudeStartDir.Load(); d != nil {
		if dir, ok := claudeprofile.AbsoluteDirectory(n.home, *d); ok {
			return dir
		}
	}
	return n.defaultClaudeDir()
}

// privateProfile: profile (a conversation's Claude config directory, "" for none) is one Persona created, below
// assistantProfilesRoot, and none of the user's own (~/.claude, the node's default, claude_start_dir).
func (n *Node) privateProfile(profile string) bool {
	if profile == "" || n.home == "" {
		return false
	}
	return claudeprofile.PrivateDirectory(n.assistantProfilesRoot(), profile,
		filepath.Join(n.home, ".claude"), n.defaultClaudeDir(), n.userClaudeDir())
}

// assistantUserSetup adds to an assistant start's merged settings s, for a conversation in cwd and a private profile,
// the excludes of ~/.claude's instructions (both spellings of a symlinked home, merged with any already there) and the
// user's skill switches that are off (userSkillsOff; a name s sets keeps its value).
func (n *Node) assistantUserSetup(s map[string]any, cwd, profile string) {
	if !n.privateProfile(profile) {
		return
	}
	claudeprofile.ApplyUserSetup(s, n.home, n.userSkillsOff(profile, cwd))
}

// userSkillsOff is the skillOverrides a conversation in a private profile takes from the user's own settings.json (in
// userClaudeDir): its entries whose value is "off", less the names the conversation's own settings files set (its
// profile's settings.json, cwd's .claude/settings.json and settings.local.json), which keep their values. nil in any
// other profile. The skill catalog (visibleClaudeSkills) reads the same, so it lists what the conversation can use.
func (n *Node) userSkillsOff(profile, cwd string) map[string]any {
	if !n.privateProfile(profile) {
		return nil
	}
	return claudeprofile.DisabledSkills(n.userClaudeDir(), profile, cwd)
}
