package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/slashcommands"
)

type codexSkillList = codex.SkillList

func (n *Node) codexSkillCatalog(ctx context.Context, in skillCatalogRequest) ([]assistantskills.Entry, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out codexSkillList
	n.mu.Lock()
	p := n.procs[in.SessionID]
	n.mu.Unlock()
	cwd := n.realDir(in.Cwd)
	if p != nil && p.alive() && p.cx != nil && p.launcher == in.Launcher && p.cwd == in.Cwd {
		if err := p.cx.call(ctx, "skills/list", map[string]any{"cwds": []string{cwd}, "forceReload": true}, &out); err != nil {
			return nil, false, err
		}
	} else if err := n.probeCodexSkills(ctx, in.Launcher, cwd, &out); err != nil {
		return nil, false, err
	}
	return n.codexSkillEntries(cwd, out)
}

func (n *Node) codexSkillEntries(cwd string, out codexSkillList) ([]assistantskills.Entry, bool, error) {
	skills, complete, err := out.Entries(n.home, cwd)
	return slashcommands.Entries(skills), complete, err
}

// probeCodexSkills asks the driver of launcher for the skills it has in cwd, with those Persona gives a conversation there
// (.claude/skills, as codexConn.start sets them). An error says nothing of the shell's: it can hold private configuration.
func (n *Node) probeCodexSkills(ctx context.Context, launcher, cwd string, out *codexSkillList) error {
	h := n.launcherDriver(launcher, "")
	if h == nil {
		return errDriverAway(ctx, n.agentKindOf(launcher, ""))
	}
	params := map[string]any{"launcher": launcher, "cwd": cwd}
	root := filepath.Join(cwd, ".claude", "skills")
	if st, err := os.Stat(root); err == nil && st.IsDir() {
		params["roots"] = []string{root}
	}
	if err := h.peer.Call(ctx, "launchers.skills", params, out); err != nil {
		return errors.New("runtime could not provide the skill catalog")
	}
	return nil
}
