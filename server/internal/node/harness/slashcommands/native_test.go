package slashcommands

import (
	"bytes"
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAgyCatalogUsesLocalSkillsAndSeparatesTerminalCommands(t *testing.T) {
	t.Parallel()
	probe := func(context.Context, ...string) (*exec.Cmd, error) {
		t.Fatal("Agy catalog started a subprocess")
		return nil, ErrTarget
	}
	local := func(context.Context) []proto.SlashCommand {
		return []proto.SlashCommand{{Name: "project-skill", Source: proto.SlashSkill}}
	}
	for _, headless := range []bool{false, true} {
		rows := discover(context.Background(), Target{Agent: "agy", Headless: headless}, probe, local)
		has := func(word string) bool {
			return slices.ContainsFunc(rows, func(row proto.SlashCommand) bool { return row.Name == word })
		}
		if !has("/plan") || !has("/swarm") || !has("/project-skill") || has("/artifact") == headless || has("/compact") == headless {
			t.Fatalf("headless=%v catalog = %v", headless, rows)
		}
	}
}

func TestClaudeMatchesItsInitializeResponse(t *testing.T) {
	t.Parallel()
	var sent bytes.Buffer
	wire := strings.NewReader(`{"type":"control_response","response":{"request_id":"someone-else","response":{"commands":[{"name":"wrong"}]}}}
{"type":"control_response","response":{"request_id":"persona-slash","response":{"commands":[{"name":"test-skill","description":"A test action"}],"slash_commands":["status"]}}}`)
	rows, err := claudeCommands(&sent, wire)
	if err != nil || len(rows) != 2 || rows[0].Name != "test-skill" || rows[1].Name != "status" {
		t.Fatalf("command catalog = %v, %v", rows, err)
	}
	if !strings.Contains(sent.String(), `"subtype":"initialize"`) {
		t.Fatalf("initialize not sent: %q", sent.String())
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

func TestCacheIsolatesTargetsAndExpires(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	catalog := New(func() time.Time { return now })
	seen := 0
	fail := func(context.Context, ...string) (*exec.Cmd, error) {
		seen++
		return nil, ErrTarget
	}
	list := func(cwd string) []proto.SlashCommand {
		return catalog.List(context.Background(), Target{Agent: "codex", Launcher: "example", Cwd: cwd}, fail, nil)
	}
	for _, cwd := range []string{"/example/a", "/example/a", "/example/b"} {
		if rows := list(cwd); len(rows) != 0 {
			t.Fatalf("failed probe gave %v", rows)
		}
	}
	if seen != 2 {
		t.Fatalf("same directory started %d probes across two targets", seen)
	}
	now = now.Add(retryIn)
	_ = list("/example/a")
	if seen != 3 {
		t.Fatalf("expired cache did not refresh: %d probes", seen)
	}
}
