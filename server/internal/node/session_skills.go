package node

import (
	"cmp"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/slashcommands"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// sessionSkillCatalog derives the execution environment from the target, never from client paths or launchers.
// A catalog read does not join, resume or start a conversation.
func (n *Node) sessionSkillCatalog(ctx context.Context, owner, id string) (assistantskills.Catalog, error) {
	unavailable := func() (assistantskills.Catalog, error) {
		return assistantskills.Catalog{}, skillSelectionError(assistantskills.ErrReference)
	}
	if owner == "" || id == "" || n.isAssistantSession(id) || n.runtimeAssistant(id) || n.guestOf(id) != nil {
		return unavailable()
	}
	if c, t, err := n.codexOwner(id); err == nil && n.runtimes.ownerOf(id) == nil {
		if !filepath.IsAbs(t.cwd) {
			return unavailable()
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var out codexSkillList
		if err := c.wire.Call(ctx, "skills/list", map[string]any{"cwds": []string{t.cwd}, "forceReload": true}, &out); err != nil {
			return unavailable()
		}
		entries, complete, err := n.codexSkillEntries(t.cwd, out)
		if err != nil {
			return unavailable()
		}
		// The exact connection (and its actual CODEX_HOME) is the execution boundary. Never probe another launcher.
		scope, _ := json.Marshal([]string{owner, n.machineID, id, t.cwd, c.spec.Home, c.generation})
		return assistantskills.Catalog{Version: 1, Complete: complete, Skills: assistantskills.Bind(string(scope), entries)}, nil
	}
	catalog, err := n.commandCatalog(ctx, owner, proto.SlashCommandQuery{SessionID: id})
	if err != nil {
		return unavailable()
	}
	return catalog, nil
}

func (n *Node) sessionSelectedSkills(ctx context.Context, id, text string) ([]assistantskills.Entry, error) {
	refs, err := assistantskills.References(text)
	if err != nil {
		return nil, skillSelectionError(err)
	}
	if len(refs) == 0 {
		return nil, nil
	}
	owner, _ := ctx.Value(skillOwnerKey{}).(string)
	catalog, err := n.sessionSkillCatalog(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	selected, err := assistantskills.Resolve(text, catalog.Skills)
	if err != nil {
		return nil, skillSelectionError(err)
	}
	return selected, nil
}

func skillSelection(entries []assistantskills.Entry) []proto.RuntimeSkill {
	selected := make([]proto.RuntimeSkill, len(entries))
	for i, e := range entries {
		selected[i] = proto.RuntimeSkill{Name: e.Name, Path: e.Path, Ref: e.ID}
	}
	return selected
}

func selectedSkillInstructions(entries []assistantskills.Entry) string {
	return harness.SkillContext(skillSelection(entries))
}

func init() { nodeRPC(devicewire.SlashCommandsMethod, (*Node).listSlashCommands) }

// listSlashCommands is the text-only projection for launch drafts, inspectors and older clients.
func (n *Node) listSlashCommands(ctx context.Context, q proto.SlashCommandQuery) (proto.SlashCommandCatalog, error) {
	catalog, err := n.commandCatalog(ctx, "", q)
	return proto.SlashCommandCatalog{Commands: slashcommands.Legacy(catalog)}, err
}

func (h *runtimeConn) supportsCatalog() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hello.Caps.SessionCatalog
}

func (n *Node) runtimeInventory(ctx context.Context, h *runtimeConn, id string) (proto.RuntimeCatalog, error) {
	var out proto.RuntimeCatalog
	err := h.peer.Call(ctx, proto.MethodSessionCatalog, map[string]string{"session_id": id}, &out)
	if err != nil {
		return out, err
	}
	if n.runtimes.ownerOf(id) != h {
		return out, slashcommands.ErrTarget
	}
	return out, nil
}

func (n *Node) commandCatalog(ctx context.Context, owner string, q proto.SlashCommandQuery) (assistantskills.Catalog, error) {
	target, err := n.slashTarget(ctx, q)
	empty := assistantskills.Catalog{Version: 1, Skills: []assistantskills.Entry{}}
	if err != nil {
		return empty, err
	}
	adapter := n.nativeHarness(target.Agent)
	if flag := adapter.SlashDisableArgument(); flag != "" {
		probe, err := n.keptProbe(ctx, target.Launcher)
		if err == nil && slices.Contains(probe.Args, flag) {
			return empty, nil
		}
	}
	var inventory proto.RuntimeCatalog
	var serial int
	if q.SessionID != "" && target.Headless {
		h := n.runtimes.ownerOf(q.SessionID)
		if h == nil {
			return empty, slashcommands.ErrTarget
		}
		if h.supportsCatalog() {
			serial = h.serial
			inventory, err = n.runtimeInventory(ctx, h, q.SessionID)
			if err != nil {
				return empty, err
			}
		} else if owner != "" {
			return empty, slashcommands.ErrTarget
		}
	}
	sources := slashcommands.Sources{
		Workspace: func(cwd string) ([]assistantskills.Entry, error) { return n.workspaceSkills(cwd, false) },
		Profile: func(t slashcommands.Target) ([]assistantskills.Entry, []proto.SlashCommand, error) {
			skills, err := n.claudeAgentSkills(ctx, t, false)
			if err != nil || t.Headless {
				return skills, nil, err
			}
			return skills, slashcommands.ClaudeCommands(t.Cwd, t.Profile, n.home), nil
		},
		Command: func(ctx context.Context, args ...string) (*exec.Cmd, error) {
			cmd, err := n.launcherCmd(ctx, target.Launcher, "", args...)
			if err != nil {
				return nil, err
			}
			cmd.Dir = target.Cwd
			cmd.Env = shellcmd.WithoutEnv(cmd.Environ(), []string{"CODEX_THREAD_ID", "PERSONA_AGENT"})
			return cmd, nil
		},
	}
	out, err := adapter.Bridge().Catalog(ctx, target, inventory, sources)
	if err != nil {
		return empty, err
	}
	scope, _ := json.Marshal([]any{owner, n.machineID, q.SessionID, target, serial, n.executionFingerprint(target.Launcher, modelExecution{})})
	out.Skills = assistantskills.Bind(string(scope), out.Skills)
	return out, nil
}

func (n *Node) slashTarget(ctx context.Context, q proto.SlashCommandQuery) (slashcommands.Target, error) {
	bad := slashcommands.Target{}
	var cwd, launcher, agent, profile string
	var headless bool
	if q.SessionID != "" {
		if q.Cwd != "" || q.Launcher != "" || len(q.SessionID) > 256 {
			return bad, slashcommands.ErrTarget
		}
		id := q.SessionID
		if n.codexBlocked(id) || n.isAssistantSession(id) || n.runtimeAssistant(id) || n.guestOf(id) != nil || n.pendingSwitch(id) != nil {
			return bad, slashcommands.ErrTarget
		}
		n.mu.Lock()
		row, live := n.agents[id]
		n.mu.Unlock()
		if live && host.ParsePane(row.PaneID).Kind == host.Herdr {
			st, _ := n.state.Get(id)
			cwd, agent, launcher, profile = row.Cwd, row.Agent, st.Launcher, st.ConfigDir
		} else if row, _, ok := n.runtimes.rowOf(id); ok && row.Capabilities != nil && row.Capabilities.Send {
			cwd, agent, launcher, headless = row.Cwd, row.Agent, cmp.Or(row.Launcher, row.Agent), true
		} else {
			return bad, slashcommands.ErrTarget
		}
		agent = cmp.Or(agent, "claude")
		if n.nativeHarness(agent).SlashProfileEnvironment() != "" {
			// A managed runtime uses the launcher's policy and scoped skill plugin.
			// Only an attached terminal discovers its profile from the process.
			if !headless {
				if run, ok := n.sessionEnv(id); ok && run.ConfigDir != "" {
					profile = run.ConfigDir
				}
			}
			if launcher == "" {
				launcher = n.inferLauncher(id)
			}
		}
		if launcher == "" {
			launcher = agent
		}
	} else {
		cwd, launcher = q.Cwd, q.Launcher
		if !shellcmd.NameRe.MatchString(launcher) || isCodexAppLauncher(launcher) ||
			!filepath.IsAbs(cwd) || len(cwd) > 4096 {
			return bad, slashcommands.ErrTarget
		}
		if n.nativeHarness(launcher).HasSlashCommands() {
			agent = launcher
		} else {
			if !n.knownLauncher(ctx, launcher) {
				return bad, slashcommands.ErrTarget
			}
			agent = n.agentKindOf(launcher, "")
		}
		headless = harness.BuiltinStartRoute(agent) == harness.StartRuntime
	}
	if !n.nativeHarness(agent).HasSlashCommands() {
		return bad, slashcommands.ErrTarget
	}
	if !filepath.IsAbs(cwd) || !shellcmd.NameRe.MatchString(launcher) || n.cwdBlocked(cwd) {
		return bad, slashcommands.ErrTarget
	}
	cwd, info, err := n.statSafe(cwd)
	if err != nil || !info.IsDir() || n.cwdBlocked(cwd) {
		return bad, slashcommands.ErrTarget
	}
	if n.nativeHarness(agent).SlashProfileEnvironment() != "" {
		profile, err = n.claudeSkillProfile(ctx, launcher, profile)
		if err != nil {
			return bad, err
		}
	}
	return slashcommands.Target{Agent: agent, Launcher: launcher, Cwd: cwd, Profile: profile,
		Headless: headless}, nil
}
