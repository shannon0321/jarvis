package applaunch

import (
	"os"
	"path/filepath"
	"reflect"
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

func TestLoadMergesLegacyAndCurrentDeclarations(t *testing.T) {
	dir := t.TempDir()
	for file, data := range map[string]string{
		LegacyFilename: `{"legacy":{"command":["legacy"]},"shared":{"command":["before"]}}`,
		Filename:       `{"shared":{"command":["after"],"protocol_family":"acp"}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list, err := Load(dir)
	if err != nil || len(list) != 2 || list[0].Agent() != "codex" || list[1].Agent() != "agy" || list[1].Command[0] != "after" {
		t.Fatalf("Load = %+v, %v", list, err)
	}
}

func TestMergeListsDeclarationsAsCodexLaunchers(t *testing.T) {
	discovered := []proto.Launcher{{Name: "claude"}, {Name: "agent", Source: "zshrc"}}
	list := Merge(discovered, []Launcher{{Name: "agent", Command: []string{"agent", "-q"}, DisplayName: "Agent"}})
	want := []proto.Launcher{{Name: "claude"},
		{Name: "agent", Agent: "codex", Source: "path", DisplayName: "Agent", PromptOptional: true}}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("Merge = %+v", list)
	}
	if discovered[1].Source != "zshrc" {
		t.Fatal("Merge changed the discovered list")
	}
	if list := Merge(discovered, nil); !reflect.DeepEqual(list, discovered) {
		t.Fatalf("with nothing declared: %+v", list)
	}
}
