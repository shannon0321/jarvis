package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// SkillList is the per-workspace answer of the owning app-server.
type SkillList struct {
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

func (out SkillList) Entries(home, cwd string) ([]proto.RuntimeSkill, bool, error) {
	entries := []proto.RuntimeSkill{}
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
				if rel, err := filepath.Rel(home, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					root = "~/" + filepath.ToSlash(rel)
				}
				entries = append(entries, proto.RuntimeSkill{Name: s.Name, Description: s.Description, Path: path,
					Source: s.Scope + " · " + root})
			}
		}
	}
	if !found {
		return nil, false, errors.New("runtime returned no skill inventory for this directory")
	}
	return entries, complete, nil
}

// catalog reads the conversation's existing connection without starting or resuming a thread.
func (r *Runtime) catalog(ctx context.Context, s *companionSession) (proto.RuntimeCatalog, error) {
	r.mu.Lock()
	app, cwd := s.process, s.row.Cwd
	r.mu.Unlock()
	var inv proto.RuntimeCatalog
	if app == nil {
		return inv, errors.New("skill owner unavailable")
	}
	var out SkillList
	if err := app.wire.Call(ctx, "skills/list", map[string]any{"cwds": []string{cwd}, "forceReload": true}, &out); err != nil {
		return inv, err
	}
	r.mu.Lock()
	current := s.process == app && r.sessions[s.row.SessionID] == s
	r.mu.Unlock()
	if !current {
		return inv, errors.New("skill owner unavailable")
	}
	home, _ := os.UserHomeDir()
	var err error
	inv.Skills, inv.Complete, err = out.Entries(home, cwd)
	return inv, err
}
