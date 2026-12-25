package applaunch

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func declare(t *testing.T, text string) ([]Launcher, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, Filename), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(dir)
}

func TestLoadReadsDeclarationsInNameOrder(t *testing.T) {
	got, err := declare(t, `{
		"work-agent": {"command": ["/opt/agent/bin/agent", "--profile", "work"], "model": "example-model"},
		"agent": {"command": ["agent"], "display_name": "Example Agent"}
	}`)
	want := []Launcher{
		{Name: "agent", Command: []string{"agent"}, DisplayName: "Example Agent"},
		{Name: "work-agent", Command: []string{"/opt/agent/bin/agent", "--profile", "work"}, Model: "example-model"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %+v, %v; want %+v", got, err, want)
	}
}

func TestLoadWithoutAFileDeclaresNothing(t *testing.T) {
	for _, dir := range []string{"", t.TempDir()} {
		if got, err := Load(dir); err != nil || got != nil {
			t.Errorf("Load(%q) = %+v, %v", dir, got, err)
		}
	}
}

func TestLoadRefusesTheWholeFileOverOneMistake(t *testing.T) {
	good := `"agent": {"command": ["agent"]}`
	for name, text := range map[string]string{
		"not JSON":         `{`,
		"trailing data":    `{} {}`,
		"an unknown field": `{` + good + `, "other": {"command": ["other"], "env": {}}}`,
		"a reserved name":  `{` + good + `, "codex": {"command": ["other"]}}`,
		"not one word":     `{` + good + `, "my agent": {"command": ["other"]}}`,
		"no command":       `{` + good + `, "other": {"command": []}}`,
		"a blank program":  `{` + good + `, "other": {"command": [" "]}}`,
		"a variable first": `{` + good + `, "other": {"command": ["HOME=/tmp", "other"]}}`,
		"a NUL in a word":  `{` + good + `, "other": {"command": ["other", "a\u0000b"]}}`,
		"an external name": `{` + good + `, "` + proto.ExternalLauncherName("a", "b") + `": {"command": ["other"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := declare(t, text)
			if err == nil || got != nil || !strings.Contains(err.Error(), Filename) {
				t.Fatalf("Load = %+v, %v", got, err)
			}
		})
	}
}

func TestMergeListsDeclarationsAsCodexLaunchers(t *testing.T) {
	discovered := []proto.Launcher{{Name: "claude"}, {Name: "agent", Source: "zshrc"}}
	list, commands := Merge(discovered, []Launcher{{Name: "agent", Command: []string{"agent", "-q"}, DisplayName: "Agent"}})
	want := []proto.Launcher{{Name: "claude"},
		{Name: "agent", Agent: "codex", Source: "path", DisplayName: "Agent", PromptOptional: true}}
	if !reflect.DeepEqual(list, want) || !slices.Equal(commands["agent"], []string{"agent", "-q"}) || len(commands) != 1 {
		t.Fatalf("Merge = %+v, %+v", list, commands)
	}
	if discovered[1].Source != "zshrc" {
		t.Fatal("Merge changed the discovered list")
	}
	if list, commands := Merge(discovered, nil); !reflect.DeepEqual(list, discovered) || len(commands) != 0 {
		t.Fatalf("with nothing declared: %+v %+v", list, commands)
	}
}
