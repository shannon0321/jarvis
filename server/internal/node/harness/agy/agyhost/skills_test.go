package agyhost

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// userSkillFolders makes the owner's Antigravity skill folders, one skill each, and returns them.
func userSkillFolders(t *testing.T, home string) []string {
	t.Helper()
	dirs := []string{filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".gemini", "config", "skills")}
	for _, dir := range dirs {
		if err := os.MkdirAll(filepath.Join(dir, "biz"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "biz", "SKILL.md"), []byte("---\nname: biz\n---\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dirs
}

// A private HOME used for project-only skills must exclude both user roots.
func TestThePrivateHomeHoldsNoUserSkillFolder(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	owner := filepath.Join(root, "account")
	userSkillFolders(t, owner)
	cfg := Config{Home: owner, Data: filepath.Join(root, "shared"), Config: filepath.Join(root, "config"), NodeHome: filepath.Join(root, "node")}
	dir := filepath.Join(root, "host")
	if _, err := prepareProfile("darwin", dir, cfg); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".agents", filepath.Join(".gemini", "config", "skills")} {
		if _, err := os.Lstat(filepath.Join(dir, "home", rel)); !os.IsNotExist(err) {
			t.Errorf("the private home has the owner's %s: %v", rel, err)
		}
	}
}

// Only an assistant conversation's server hides the owner's skill folders, and only the ones the node's skill scope
// names (Config.SkillMask, injected); hidden behind an empty directory of the host's own.
func TestOnlyAnAssistantServerHidesTheUserSkillFolders(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	folders := userSkillFolders(t, home)
	workspace := filepath.Join(root, "work")
	confine := func(h, w string) []string {
		if h != home || w != workspace {
			t.Errorf("the mask was asked for %q in %q", h, w)
		}
		return folders
	}
	mask := func(m *Manager, name string, profile Profile) []string {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := m.prepare(dir, workspace, Launch{Binary: "fixture"}, nil, profile); err != nil {
			t.Fatal(err)
		}
		var spec launchSpec
		if err := readJSON(filepath.Join(dir, "launch.json"), &spec); err != nil {
			t.Fatal(err)
		}
		return spec.Mask
	}
	confined := New(Config{Root: root, Data: filepath.Join(root, "data"), Home: home, NodeHome: root, SkillMask: confine})
	if got := mask(confined, "agy-worker", Profile{}); got != nil {
		t.Fatalf("a worker's server hides %v", got)
	}
	plain := New(Config{Root: root, Data: filepath.Join(root, "data"), Home: home, NodeHome: root})
	if got := mask(plain, "agy-inherit", Profile{Assistant: true}); got != nil {
		t.Fatalf("a node without a skill scope hides %v", got)
	}
	if got := mask(confined, "agy-assistant", Profile{Assistant: true}); !slices.Equal(got, folders) {
		t.Fatalf("hidden %v, want %v", got, folders)
	}
	entries, err := os.ReadDir(emptySkills(filepath.Join(root, "agy-assistant")))
	if runtime.GOOS != "linux" {
		if !os.IsNotExist(err) {
			t.Errorf("unexpected mount directory: %v", err)
		}
		return
	}
	if err != nil || len(entries) != 0 {
		t.Fatalf("the folders are not hidden behind an empty directory: %v %v", entries, err)
	}
}
