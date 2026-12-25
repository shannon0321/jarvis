package sessioncap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// Session identifies an existing session to which the owner has assigned a custom policy.
// Only local role files can bind a session. Extension contributions supply reusable profiles.
type Session struct {
	Machine string `json:"machine_id"`
	ID      string `json:"session_id"`
}

type roleFile struct {
	RoleCapabilityProfile
	Sessions     []Session `json:"sessions,omitempty"`
	Capabilities *struct {
		IncludeTags []string `json:"include_tags"`
		AllowTools  []string `json:"allow_tools"`
		DenyTools   []string `json:"deny_tools"`
	} `json:"capabilities,omitempty"`
}

// Load resolves the manager-owned assignment for a session. An absent roles directory leaves
// the built-in policy in effect. Contributions and files share one namespace. A profile that cannot be applied is
// left out and told in Skipped: one broken file must not take every session's tools. What it narrowed is open until it
// is fixed.
func Load(home string, session Session, base Policy, contributions []json.RawMessage) (Policy, error) {
	dir := filepath.Join(home, "roles")
	files, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return Policy{}, err
	}
	profiles := make(map[Role]RoleCapabilityProfile)
	var assigned Role
	add := func(raw []byte, local bool) error {
		var doc roleFile
		if err := json.Unmarshal(raw, &doc); err != nil {
			return err
		}
		profile := doc.RoleCapabilityProfile
		if profile.ID == "" || profile.Extends == "" || builtin(profile.ID).ID != "" || profiles[profile.ID].ID != "" {
			return fmt.Errorf("invalid or duplicate role %q", profile.ID)
		}
		if doc.Capabilities != nil {
			profile.IncludeTags = append(profile.IncludeTags, doc.Capabilities.IncludeTags...)
			profile.AllowTools = append(profile.AllowTools, doc.Capabilities.AllowTools...)
			profile.DenyTools = append(profile.DenyTools, doc.Capabilities.DenyTools...)
		}
		for name, schema := range profile.SchemaOverrides {
			if !bytes.HasPrefix(bytes.TrimSpace(schema), []byte("{")) {
				return fmt.Errorf("role %q schema override for %q must be a JSON object", profile.ID, name)
			}
		}
		profiles[profile.ID] = profile
		if local && slices.Contains(doc.Sessions, session) {
			if assigned != "" {
				return fmt.Errorf("multiple role assignments for a session")
			}
			assigned = profile.ID
		}
		return nil
	}
	var skipped []error
	for _, raw := range contributions {
		if err := add(raw, false); err != nil {
			skipped = append(skipped, fmt.Errorf("extension role: %w", err))
		}
	}
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err == nil {
			err = add(raw, true)
		}
		if err != nil {
			skipped = append(skipped, fmt.Errorf("roles/%s: %w", file.Name(), err))
		}
	}
	seen := map[Role]bool{}
	for assigned != "" && assigned != base.Role() {
		p, ok := profiles[assigned]
		if !ok || seen[assigned] {
			// The layers found so far only narrow the verified role, which stays the ceiling.
			skipped = append(skipped, fmt.Errorf("role %q must inherit the session's %q role without a cycle", assigned, base.Role()))
			break
		}
		seen[assigned] = true
		base.layers = append(base.layers, p)
		assigned = p.Extends
	}
	slices.Reverse(base.layers)
	base.skipped = errors.Join(skipped...)
	return base, nil
}
