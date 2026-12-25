package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
)

type codexSkillList struct {
	Data []struct {
		Cwd    string `json:"cwd"`
		Skills []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Path        string `json:"path"`
			Scope       string `json:"scope"`
			Enabled     bool   `json:"enabled"`
		} `json:"skills"`
		Errors []json.RawMessage `json:"errors"`
	} `json:"data"`
}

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
	entries := []assistantskills.Entry{}
	found, complete := false, true
	for _, data := range out.Data {
		if filepath.Clean(data.Cwd) != filepath.Clean(cwd) {
			continue
		}
		found = true
		complete = complete && len(data.Errors) == 0
		for _, s := range data.Skills {
			if s.Enabled && s.Name != "" && filepath.IsAbs(s.Path) && filepath.Base(s.Path) == "SKILL.md" {
				st, err := os.Stat(s.Path)
				if err != nil || !st.Mode().IsRegular() {
					complete = false
					continue
				}
				path, err := filepath.EvalSymlinks(s.Path)
				if err != nil {
					complete = false
					continue
				}
				root := filepath.Dir(filepath.Dir(s.Path))
				if rel, err := filepath.Rel(n.home, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					root = "~/" + filepath.ToSlash(rel)
				}
				entries = append(entries, assistantskills.Entry{Name: s.Name, Description: s.Description, Path: path,
					Source: s.Scope + " · " + root})
			}
		}
	}
	if !found {
		return nil, false, errors.New("runtime returned no skill inventory for this directory")
	}
	return entries, complete, nil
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
