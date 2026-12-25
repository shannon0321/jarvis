package node

// Golden test for the message the node writes into an assistant conversation. Regenerate after an
// intended change with UPDATE_GOLDEN=1 go test ./internal/node -run Golden, and read the diff.

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func goldenNode(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || got != string(want) {
		t.Errorf("%s: got\n%s\nwant (%v)\n%s", name, got, err, want)
	}
}

func TestGoldenRuntimeInstructions(t *testing.T) {
	n, home := testNode(t)
	n.logger = log.New(io.Discard, "", 0)
	g := exampleGate("")
	g.Tool = &proto.GateTool{Name: "example_api", Description: "Run ex."}
	n.larkCfg, n.larkCfgAt = proto.AssistantLark{Gates: []proto.CommandGate{g}}, time.Now().Add(time.Hour)
	cwd := filepath.Join(home, ".persona", "assistant")
	if got := n.runtimeInstructions(cwd); got != "" {
		t.Fatalf("instructions without an installed gate = %q", got)
	}
	script := filepath.Join(cwd, ".agents", "skills", "example", "scripts", "ex.sh")
	_ = os.MkdirAll(filepath.Dir(script), 0o755)
	_ = os.WriteFile(script, []byte("#!/bin/bash\n"), 0o755)
	goldenNode(t, "runtime_instructions.gate", n.runtimeInstructions(cwd))
}
