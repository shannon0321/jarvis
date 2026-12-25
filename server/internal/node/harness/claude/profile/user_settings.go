package profile

import (
	"path/filepath"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
)

// ApplyUserSetup carries instructions exclusions and disabled skills into a
// prepared private-profile settings document.
func ApplyUserSetup(s map[string]any, home string, off map[string]any) {
	excludes, _ := s["claudeMdExcludes"].([]any)
	homes := []string{home}
	if real, err := filepath.EvalSymlinks(home); err == nil && real != filepath.Clean(home) {
		homes = append(homes, real)
	}
	for _, home := range homes {
		for _, f := range []string{filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(home, ".claude", "rules", "**")} {
			if !slices.Contains(excludes, any(f)) {
				excludes = append(excludes, f)
			}
		}
	}
	s["claudeMdExcludes"] = excludes
	if len(off) > 0 {
		overrides, _ := s["skillOverrides"].(map[string]any)
		if overrides == nil {
			overrides = map[string]any{}
		}
		for name, value := range off {
			if _, set := overrides[name]; !set {
				overrides[name] = value
			}
		}
		s["skillOverrides"] = overrides
	}
}

// DisabledSkills reads the user profile switches that the target profile and project leave unset.
func DisabledSkills(userDir, profile, cwd string) map[string]any {
	user, err := harness.ReadSettings(filepath.Join(userDir, "settings.json"))
	if err != nil {
		return nil
	}
	values, _ := user["skillOverrides"].(map[string]any)
	own := []string{filepath.Join(profile, "settings.json")}
	if cwd != "" {
		own = append(own, filepath.Join(cwd, ".claude", "settings.json"), filepath.Join(cwd, ".claude", "settings.local.json"))
	}
	set := map[string]bool{}
	for _, file := range own {
		if s, err := harness.ReadSettings(file); err == nil {
			ours, _ := s["skillOverrides"].(map[string]any)
			for name := range ours {
				set[name] = true
			}
		}
	}
	var off map[string]any
	for name, value := range values {
		if value == "off" && !set[name] {
			if off == nil {
				off = map[string]any{}
			}
			off[name] = "off"
		}
	}
	return off
}
