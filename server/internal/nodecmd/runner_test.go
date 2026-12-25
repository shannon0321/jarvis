package nodecmd

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// A conversation forked and not yet answered is asked for its transcript while the driver still reads State, before
// there is a driver to ask the host through: the runner of a new build panicked there, on every start.
func TestAClaudeRunnerStartsWithAPendingFork(t *testing.T) {
	dir := testhome.ShortDir(t)
	t.Setenv("HOME", dir)
	t.Setenv("PERSONA_HOME", dir)
	const id = "11111111-2222-4333-8444-555555555555"
	state, err := json.Marshal([]map[string]any{{"session_id": id, "launcher": "claude", "cwd": dir,
		"pending_fork": map[string]any{"source": "66666666-7777-4888-8999-000000000000"},
		"started_at":   time.Now(), "updated_at": time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "companions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "companions", "claude.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := newRunnerDriver(t.Context(), noderunner.Record{Kind: "claude", Gen: "v2", Instance: "instance"}, dir, "personad",
		log.New(io.Discard, "", 0).Printf)
	if err != nil {
		t.Fatal(err)
	}
	if held, _ := d.held(); held != 1 {
		t.Fatalf("the runner holds %d conversations, want the forked one", held)
	}
}
