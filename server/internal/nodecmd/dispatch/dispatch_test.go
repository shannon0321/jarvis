package dispatch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/update"
)

func TestSandboxEntryWorksWithoutSiblingPrograms(t *testing.T) {
	t.Parallel()
	for _, command := range []string{sandbox.RunCommand, sandbox.AgentExecCommand, mcpscript.Command} {
		if NodeCommand(command) {
			t.Errorf("%s delegated out of the sandbox", command)
		}
	}
}

func TestCheckedExecutableSurvivesPathReplacement(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Linux descriptor execution")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "persona-node")
	if err := os.WriteFile(path, []byte("checked"), 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	next := filepath.Join(dir, "next")
	if err := os.WriteFile(next, []byte("withdrawn"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
	exe, err := update.ExecPath(file)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(exe); err != nil || string(got) != "checked" {
		t.Fatalf("execution selected %q, %v", got, err)
	}
}
