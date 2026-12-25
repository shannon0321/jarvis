package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// A runtime that ends normally stops its workers. One that crashes cannot,
// and an orphaned `claude -p` keeps working while its background agents run,
// next to the process the resumed conversation gets. Each worker is recorded
// with the runtime that owns it: a runtime stops the orphans as it starts, and
// again before it runs a conversation.

type workerRecord struct {
	PID        int    `json:"pid"`
	Start      string `json:"start"`
	Session    string `json:"session,omitempty"`
	Owner      int    `json:"owner"`
	OwnerStart string `json:"owner_start"`
}

// stopWorkerGroup ends an orphaned worker's process group.
var stopWorkerGroup = func(pid int) error { return osproc.StopGroup(pid, true) }

func (r *Runtime) workerDir() string {
	if r.cfg.State == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(r.cfg.State), "claude-workers")
}

// recordWorker notes a started worker and returns what forgets it once it exits.
func (r *Runtime) recordWorker(session string, proc Process) func() {
	dir := r.workerDir()
	identified, ok := proc.(interface{ PID() int })
	if dir == "" || !ok {
		return func() {}
	}
	pid, owner := identified.PID(), os.Getpid()
	rec := workerRecord{PID: pid, Start: osproc.Identify(pid).Start, Session: session, Owner: owner, OwnerStart: osproc.Identify(owner).Start}
	path := filepath.Join(dir, strconv.Itoa(pid)+".json")
	raw, err := json.Marshal(rec)
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err == nil {
		err = os.WriteFile(path, raw, 0o600)
	}
	if err != nil {
		r.cfg.Logf("claude: record worker: %v", err)
		return func() {}
	}
	return func() { _ = os.Remove(path) }
}

// reapOrphans stops the recorded workers whose runtime is gone.
func (r *Runtime) reapOrphans() {
	dir := r.workerDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec workerRecord
		if json.Unmarshal(raw, &rec) == nil && (osproc.ProcIdentity{Start: rec.OwnerStart}).StillIs(rec.Owner) {
			continue // its runtime still runs and stops it itself
		}
		if (osproc.ProcIdentity{Start: rec.Start}).StillIs(rec.PID) {
			if err := stopWorkerGroup(rec.PID); err != nil {
				r.cfg.Logf("claude: stop orphaned worker %d: %v", rec.PID, err)
				continue
			}
			r.cfg.Logf("claude: stopped worker %d that an ended runtime left for session %s", rec.PID, rec.Session)
		}
		_ = os.Remove(path)
	}
}
