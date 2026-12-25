package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

func TestARuntimeStopsTheWorkersAnEndedRuntimeLeft(t *testing.T) {
	r := NewRuntime(Config{State: filepath.Join(t.TempDir(), "sessions.json")})
	dir := r.workerDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	self := os.Getpid()
	alive := osproc.Identify(self).Start
	if alive == "" {
		t.Skip("process start times are unreadable here")
	}
	write := func(name string, rec workerRecord) {
		raw, _ := json.Marshal(rec)
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A live worker whose runtime has ended, one whose runtime still runs,
	// and a worker that already exited.
	write("orphan.json", workerRecord{PID: self, Start: alive, Session: "orphaned", Owner: self, OwnerStart: "ended"})
	write("owned.json", workerRecord{PID: self, Start: alive, Session: "owned", Owner: self, OwnerStart: alive})
	write("gone.json", workerRecord{PID: self, Start: "exited", Session: "gone", Owner: self, OwnerStart: "ended"})
	var stopped []int
	previous := stopWorkerGroup
	stopWorkerGroup = func(pid int) error { stopped = append(stopped, pid); return nil }
	defer func() { stopWorkerGroup = previous }()
	r.reapOrphans()
	if !slices.Equal(stopped, []int{self}) {
		t.Fatalf("stopped %v, want only the orphan", stopped)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 1 || left[0].Name() != "owned.json" {
		t.Fatalf("records left = %v, want the owned one", left)
	}
}
