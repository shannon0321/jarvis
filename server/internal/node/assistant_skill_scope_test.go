package node

import (
	"os"
	"path/filepath"
	"testing"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"

	"github.com/shannon0321/jarvis/server/internal/node/harness/skillscope"
)

// The node's skill scope reaches a Claude assistant conversation's settings: with "project" the skills of the user's
// own folders go off by name and Persona's own in the conversation directory stay; by default nothing goes off but
// the development skills that always do.
func TestAssistantClaudeSettingsFollowTheSkillScope(t *testing.T) {
	n := assistantNode(t)
	n.dir = t.TempDir()
	cwd := filepath.Join(n.home, ".persona", "assistant")
	for dir, names := range map[string][]string{
		filepath.Join(n.home, ".claude", "skills"): {"biz-orders", "persona-work"},
		filepath.Join(cwd, ".claude", "skills"):    {"persona-work"},
	} {
		for _, name := range names {
			if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name, "SKILL.md"), []byte("---\ndescription: fixture\n---\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	overrides := func(scope string) map[string]any {
		t.Helper()
		t.Setenv(skillscope.EnvScope, scope)
		path, err := n.assistantCompactionSettings("test-id", cwd, "", assistantCompaction{profile: filepath.Join(n.home, ".claude")})
		if err != nil {
			t.Fatal(err)
		}
		s, err := claudeprofile.ReadLauncherSettings(path, cwd, n.home)
		if err != nil {
			t.Fatal(err)
		}
		o, _ := s["skillOverrides"].(map[string]any)
		return o
	}
	if o := overrides(""); o["biz-orders"] != nil || o["persona-work"] != nil || o["design"] != "off" || o["ui-ux-pro-max"] != "off" {
		t.Fatalf("inherit: %v", o)
	}
	if o := overrides("project"); o["biz-orders"] != "off" || o["persona-work"] != nil || o["design"] != "off" {
		t.Fatalf("project: %v", o)
	}
}
