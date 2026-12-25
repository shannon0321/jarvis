package skillscope_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/skillscope"
)

// writeSkill puts a skill folder name, declaring declared (none when ""), below root.
func writeSkill(t *testing.T, root, name, declared string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	header := "---\ndescription: An example business workflow.\n---\n"
	if declared != "" {
		header = "---\nname: " + declared + "\ndescription: An example business workflow.\n---\n"
	}
	file := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(file, []byte(header+"\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// fixture is a made-up home with every CLI's user skill folders and a conversation directory with Persona's own
// skills; one user skill shares its name with a project one.
type fixture struct {
	home, cwd string
	paths     map[string]string // skill folder name -> real SKILL.md path
}

func newFixture(t *testing.T) fixture {
	root := t.TempDir()
	f := fixture{home: filepath.Join(root, "home"), cwd: filepath.Join(root, "home", "work", "assistant"), paths: map[string]string{}}
	add := func(rel, name, declared string) {
		f.paths[name] = writeSkill(t, filepath.Join(f.home, rel), name, declared)
	}
	add(".agents/skills", "biz-orders", "")
	add(".agents/skills", "biz-reports", "")
	add(".claude/skills", "claude-user", "claude-user-declared")
	add(".claude/skills", "persona-work", "") // also the project's: stays
	add("profile/skills", "profile-user", "")
	add(".codex/skills", "codex-user", "")
	add(".codex/skills/.system", "codex-system", "") // bundled: dropped by skills.bundled, never by path
	add(".gemini/config/skills", "agy-user", "")
	for _, rel := range []string{".claude/skills", ".agents/skills"} {
		writeSkill(t, filepath.Join(f.cwd, rel), "persona-work", "")
		writeSkill(t, filepath.Join(f.cwd, rel), "persona-view", "")
	}
	return f
}

func (f fixture) layout(os string) skillscope.Layout {
	return skillscope.Layout{Home: f.home, Cwd: f.cwd, OS: os, Getenv: func(string) string { return "" }}
}

func (f fixture) disabled(names ...string) []string {
	out := []string{"-c", "skills.bundled.enabled=false"}
	var entries []string
	for _, name := range names {
		entries = append(entries, `{path="`+f.paths[name]+`",enabled=false}`)
	}
	if len(entries) > 0 {
		out = append(out, "-c", "skills.config=["+strings.Join(entries, ",")+"]")
	}
	return out
}

type scopeCase struct {
	id     string
	layout skillscope.Layout
	want   skillscope.Launch
}

// Every harness profile answers for Project: the three that can confine their CLI's skills with what their launch
// adds, every other one (and a CLI harness from a manifest, which has no profile) as unsupported. Inherit changes
// nothing anywhere.
func TestEveryHarnessDeclaresWhatProjectSkillScopeDoes(t *testing.T) {
	f := newFixture(t)
	claudeProfile := f.layout("darwin")
	claudeProfile.ConfigDir = filepath.Join(f.home, "profile")
	cases := []scopeCase{
		{"claude", f.layout("darwin"), skillscope.Launch{Coverage: skillscope.Full, Off: []string{"claude-user-declared", "claude-user"}}},
		{"claude", claudeProfile, skillscope.Launch{Coverage: skillscope.Full, Off: []string{"profile-user", "claude-user-declared", "claude-user"}}},
		{"codex", f.layout("darwin"), skillscope.Launch{Coverage: skillscope.Full, Args: f.disabled("biz-orders", "biz-reports", "codex-user")}},
		{"agy", f.layout("darwin"), skillscope.Launch{Coverage: skillscope.Full, Mask: []string{filepath.Join(f.home, ".agents", "skills")}}},
		{"agy", f.layout("windows"), skillscope.Launch{Coverage: skillscope.Full}},
		{"agy", f.layout("linux"), skillscope.Launch{Coverage: skillscope.Full,
			Mask: []string{filepath.Join(f.home, ".agents", "skills"), filepath.Join(f.home, ".gemini", "config", "skills")}}},
		{"agy", f.layout("freebsd"), skillscope.Launch{Coverage: skillscope.Unsupported}},
	}
	adapters := map[string]skillscope.Adapter{}
	for _, p := range harness.Profiles() {
		adapters[p.ID] = p.SkillScope
		if inherit := skillscope.Plan(p.SkillScope, skillscope.Inherit, f.layout("linux")); !launchEqual(inherit, skillscope.Launch{}) {
			t.Errorf("%s: inherit changes the launch: %+v", p.ID, inherit)
		}
		if !slices.ContainsFunc(cases, func(c scopeCase) bool { return c.id == p.ID }) {
			cases = append(cases, scopeCase{p.ID, f.layout("linux"), skillscope.Launch{Coverage: skillscope.Unsupported}})
		}
	}
	for _, id := range []string{"claude", "codex", "agy", "runtime"} {
		if _, ok := adapters[id]; !ok {
			t.Errorf("harness %s has no profile", id)
		}
	}
	cases = append(cases, scopeCase{"generic manifest", f.layout("linux"), skillscope.Launch{Coverage: skillscope.Unsupported}})
	for _, c := range cases {
		got := skillscope.Plan(adapters[c.id], skillscope.Project, c.layout)
		if got.Coverage != skillscope.Full && got.Reason == "" {
			t.Errorf("%s on %s: %s without a reason", c.id, c.layout.OS, got.Coverage)
		}
		if !launchEqual(got, c.want) {
			t.Errorf("%s on %s:\n got %+v\nwant %+v", c.id, c.layout.OS, got, c.want)
		}
	}
}

// launchEqual compares what a launch does, not its wording.
func launchEqual(a, b skillscope.Launch) bool {
	return a.Coverage == b.Coverage && slices.Equal(a.Args, b.Args) && slices.Equal(a.Off, b.Off) && slices.Equal(a.Mask, b.Mask)
}

// The configuration directory and homes a launch's environment names are the ones read; the node's own are not.
func TestSkillScopeFollowsTheCLIEnvironment(t *testing.T) {
	f := newFixture(t)
	other := t.TempDir()
	writeSkill(t, filepath.Join(other, "claude", "skills"), "env-claude", "")
	codexSkill := writeSkill(t, filepath.Join(other, "codex", "skills"), "env-codex", "")
	env := map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(other, "claude"), "CODEX_HOME": filepath.Join(other, "codex")}
	l := f.layout("linux")
	l.Getenv = func(k string) string { return env[k] }
	if got := skillscope.Claude(l).Off; !slices.Contains(got, "env-claude") || slices.Contains(got, "profile-user") {
		t.Fatalf("claude off %v", got)
	}
	args := strings.Join(skillscope.Codex(l).Args, " ")
	if !strings.Contains(args, codexSkill) || strings.Contains(args, f.paths["codex-user"]) {
		t.Fatalf("codex args %s", args)
	}
}

// A user skill folder that is the conversation directory's own (a link into it) is the project's and stays.
func TestSkillScopeKeepsTheProjectsOwnSkills(t *testing.T) {
	f := newFixture(t)
	if err := os.Symlink(filepath.Join(f.cwd, ".agents", "skills", "persona-view"), filepath.Join(f.home, ".agents", "skills", "persona-view")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if args := strings.Join(skillscope.Codex(f.layout("darwin")).Args, " "); strings.Contains(args, "persona-view") || strings.Contains(args, "persona-work") {
		t.Fatalf("project skill switched off: %s", args)
	}
	if off := skillscope.Claude(f.layout("darwin")).Off; slices.Contains(off, "persona-work") || slices.Contains(off, "persona-view") {
		t.Fatalf("project skill switched off: %v", off)
	}
	l := f.layout("linux")
	l.Cwd = f.home // a conversation in the home itself: its .agents/skills is its project's
	if mask := skillscope.Agy(l).Mask; slices.Contains(mask, filepath.Join(f.home, ".agents", "skills")) {
		t.Fatalf("project folder hidden: %v", mask)
	}
}

// Only "project" confines; the default, an empty or an unknown value inherits.
func TestSkillScopeSetting(t *testing.T) {
	for value, want := range map[string]skillscope.Scope{"": skillscope.Inherit, "inherit": skillscope.Inherit, "project": skillscope.Project,
		" Project ": skillscope.Project, "user": skillscope.Inherit} {
		if got := skillscope.FromEnv(func(k string) string {
			if k != skillscope.EnvScope {
				t.Fatalf("read %s", k)
			}
			return value
		}); got != want {
			t.Errorf("%q: %s, want %s", value, got, want)
		}
	}
	if skillscope.FromEnv(nil) != skillscope.Inherit {
		t.Fatal("no environment must inherit")
	}
	f := newFixture(t)
	l := f.layout("darwin")
	l.Getenv = func(k string) string { return map[string]string{skillscope.EnvScope: "project"}[k] }
	if got := skillscope.ForAssistant(skillscope.Claude, l); len(got.Off) == 0 {
		t.Fatalf("project scope from the environment: %+v", got)
	}
}

// SwitchOff keeps the switches already there and turns the named skills off.
func TestSwitchOffKeepsOtherSkillSwitches(t *testing.T) {
	got := skillscope.SwitchOff(map[string]any{"mine": "on", "design": "on"}, "design", "biz")
	if got["mine"] != "on" || got["design"] != "off" || got["biz"] != "off" || len(got) != 3 {
		t.Fatalf("overrides %v", got)
	}
	if got := skillscope.SwitchOff("not an object", "biz"); len(got) != 1 || got["biz"] != "off" {
		t.Fatalf("overrides %v", got)
	}
}
