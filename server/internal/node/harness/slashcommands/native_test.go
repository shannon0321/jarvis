package slashcommands

import (
	"context"
	"os/exec"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAgyCatalogUsesLocalSkillsAndSeparatesTerminalCommands(t *testing.T) {
	t.Parallel()
	probe := func(context.Context, ...string) (*exec.Cmd, error) {
		t.Fatal("Agy catalog started a subprocess")
		return nil, ErrTarget
	}
	local := func(string) ([]assistantskills.Entry, error) {
		return []assistantskills.Entry{{Name: "project-skill"}}, nil
	}
	adapter := Agy()
	for _, headless := range []bool{false, true} {
		catalog, err := adapter.Discover(t.Context(), Target{Headless: headless}, proto.RuntimeCatalog{}, Sources{Workspace: local, Command: probe})
		if err != nil {
			t.Fatal(err)
		}
		rows := Project(Legacy(catalog), headless, adapter.Terminal)
		has := func(word string) bool {
			return slices.ContainsFunc(rows, func(row proto.SlashCommand) bool { return row.Name == word })
		}
		if !has("/plan") || !has("/swarm") || !has("/project-skill") || has("/artifact") == headless || has("/compact") == headless {
			t.Fatalf("headless=%v catalog = %v", headless, rows)
		}
	}
}

func TestCodexFiltersTheFeaturesDisabledByItsCLI(t *testing.T) {
	t.Parallel()
	rows := codexCommands("apps stable false\nplugins stable true\ngoals stable false\ntui_workspace stable true")
	has := func(name string) bool {
		return slices.ContainsFunc(rows, func(row proto.SlashCommand) bool { return row.Name == name })
	}
	if !has("status") || !has("plugins") || !has("worktree") || has("apps") || has("goal") || has("plan") {
		t.Fatalf("unexpected Codex catalog %v", rows)
	}
}

func TestCatalogIsScopedAndPropagatesErrors(t *testing.T) {
	adapter := Codex()
	for _, cwd := range []string{"/one", "/two"} {
		_, err := adapter.Discover(t.Context(), Target{Cwd: cwd}, proto.RuntimeCatalog{}, Sources{Command: func(context.Context, ...string) (*exec.Cmd, error) { return nil, ErrTarget }})
		if err != ErrTarget {
			t.Fatalf("discovery error: %v", err)
		}
		catalog, err := adapter.Discover(t.Context(), Target{Headless: true, Cwd: cwd}, proto.RuntimeCatalog{Skills: []proto.RuntimeSkill{{Name: "sample", Path: cwd + "/SKILL.md"}}}, Sources{})
		if err != nil || len(catalog.Skills) != 1 || catalog.Skills[0].Path != cwd+"/SKILL.md" {
			t.Fatalf("wrong inventory: %+v %v", catalog, err)
		}
	}
}

func TestCommandCatalogUsesAuthoritativeUpdates(t *testing.T) {
	adapter := Agy()
	src := Sources{Workspace: func(string) ([]assistantskills.Entry, error) { return nil, nil }}
	for _, commands := range [][]proto.SlashCommand{{{Name: "compact", Execution: proto.SlashExecutionPrompt}}, {}} {
		catalog, err := adapter.Discover(t.Context(), Target{Headless: true}, proto.RuntimeCatalog{Commands: commands}, src)
		rows := Project(catalog.Commands, true, adapter.Terminal)
		if err != nil || len(rows) != len(commands) {
			t.Fatalf("inventory %+v became %+v: %v", commands, rows, err)
		}
	}
}
