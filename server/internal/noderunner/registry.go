// Package noderunner runs a node's built-in agent drivers outside the resident host (`personad node runner`), so the
// host can be replaced (a reload, a crash and its supervisor's restart) while the turns they run go on: a runner holds
// its agents' processes and pipes, dials runtime.sock as a runtime, and dials it again when the host comes back.
//
// Each runner leaves a record in the registry (Dir): <kind>-<gen>.json says which runner it is (its instance, the
// secret it proves itself with on runtime.sock, and its process identity), and <kind>-<gen>.lock is held for as long
// as it runs, so a host that starts finds the runners still alive, adopts them, and stops or cleans up the rest.
package noderunner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// Kinds are the drivers a runner may run.
var Kinds = []string{"claude", "codex", "agy", "assistant"}

// Externalized are the kinds whose driver survives its connection and so can run in a runner; the headless assistant
// conversations stay in the host (they hold it back from a reload until their turns end, reload.HostWork).
var Externalized = []string{"codex", "claude", "agy"}

// Supports reports whether this build can start a runner of kind.
func Supports(kind string) bool { return slices.Contains(Externalized, kind) }

var genRe = lazyre.New(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Record is a runner as its registry file says.
type Record struct {
	Kind     string    `json:"kind"`
	Gen      string    `json:"gen"`
	Instance string    `json:"instance"`
	PID      int       `json:"pid"`
	Start    string    `json:"start"` // osproc.ProcIdentity of PID, against a reused pid
	At       time.Time `json:"at"`
	// Exe is the Fingerprint of the program the runner runs: the service and the host tell the installed build's
	// runner (current) from an older one (draining) by it.
	Exe string `json:"exe,omitempty"`
	// DrainStarted is when the runner began to drain, zero for a kind's current one. The host adds it (KeepDrainStart),
	// so runners of older builds have it too, and the next host reads the same.
	DrainStarted time.Time `json:"drain_started,omitzero"`
}

// Entry is a record and whether its runner still holds its lock.
type Entry struct {
	Record
	Alive bool
}

// Dir is the registry beside the node's sockets.
func Dir(socketDir string) string { return filepath.Join(socketDir, "run", "runners") }

// Valid reports whether kind and gen can name a runner (gen is a file name: a build's version or digest).
func Valid(kind, gen string) bool {
	known := false
	for _, k := range Kinds {
		known = known || k == kind
	}
	return known && genRe.MatchString(gen)
}

func base(dir, kind, gen string) string { return filepath.Join(dir, kind+"-"+gen) }

// Lease is a registered runner's hold on its record: closing it (or the process ending) lets the record go stale.
type Lease struct {
	lock *os.File
	path string
}

// Close removes the record and gives the lock back.
func (l *Lease) Close() {
	if l == nil {
		return
	}
	_ = os.Remove(l.path + ".json")
	_ = os.Remove(l.path + ".epochs.json")
	_ = os.Remove(l.path + ".lock") // still held: no other runner takes the unlinked file
	_ = l.lock.Close()
}

// ErrRunning: a runner of that kind and generation already holds its lock.
var ErrRunning = errors.New("noderunner: a runner of this kind and generation is running")

// Register takes the lock of rec's kind and generation and writes its record (this process's pid and identity).
func Register(dir string, rec Record) (*Lease, error) {
	if !Valid(rec.Kind, rec.Gen) {
		return nil, fmt.Errorf("noderunner: invalid runner %q generation %q", rec.Kind, rec.Gen)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := base(dir, rec.Kind, rec.Gen)
	lock, err := link.LockFileHandle(path+".lock", false)
	if errors.Is(err, link.ErrLocked) {
		return nil, ErrRunning
	}
	if err != nil {
		return nil, err
	}
	rec.PID, rec.Start, rec.At = os.Getpid(), osproc.Identify(os.Getpid()).Start, time.Now().UTC()
	if err := rec.write(path); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return &Lease{lock: lock, path: path}, nil
}

// write replaces the record at path whole.
func (r Record) write(path string) error {
	raw, _ := json.Marshal(r)
	tmp := path + ".json.tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path+".json")
}

// KeepDrainStart notes in rec's record when its runner began to drain, or, with a zero time, that it no longer does.
func KeepDrainStart(dir string, rec Record, at time.Time) error {
	rec.DrainStarted = at
	return rec.write(base(dir, rec.Kind, rec.Gen))
}

// List reads every record in dir with whether its runner is alive: its lock is held (taking it for an instant to see,
// as residentlock does) and its pid is still the process that wrote it.
func List(dir string) ([]Entry, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var rec Record
		// An installed build can drop a kind whose older runner still holds its lease.
		if json.Unmarshal(raw, &rec) != nil || !genRe.MatchString(rec.Kind) || !genRe.MatchString(rec.Gen) ||
			filepath.Base(f) != rec.Kind+"-"+rec.Gen+".json" {
			continue
		}
		out = append(out, Entry{Record: rec, Alive: locked(strings.TrimSuffix(f, ".json")+".lock") && rec.same()})
	}
	return out, nil
}

// same: the record's pid is still the process instance that wrote it.
func (r Record) same() bool {
	if r.Start == "" {
		return osproc.AliveMine(r.PID) // a platform with no start time: the weaker check
	}
	return osproc.ProcIdentity{Start: r.Start}.StillIs(r.PID)
}

func locked(path string) bool {
	f, err := link.LockFileHandle(path, false)
	if errors.Is(err, link.ErrLocked) {
		return true
	}
	if err == nil {
		_ = f.Close()
	}
	return false
}

// Elder reports whether a runner of rec's kind and another generation runs beside rec's.
func Elder(dir string, rec Record) bool {
	entries, _ := List(dir)
	return slices.ContainsFunc(entries, func(e Entry) bool { return e.Alive && e.Kind == rec.Kind && e.Gen != rec.Gen })
}

// Find is the live record of kind whose instance is instance (nil: none): how the host checks a runner that dials.
func Find(dir, kind, instance string) *Record {
	entries, _ := List(dir)
	for _, e := range entries {
		if e.Alive && e.Kind == kind && e.Instance == instance && instance != "" {
			rec := e.Record
			return &rec
		}
	}
	return nil
}

// Reap removes the files of runners that are gone and stops, process group and all, the live ones keep refuses
// (another generation the host no longer wants, an orphan of a host that crashed). It returns the ones it stopped.
func Reap(dir string, keep func(Record) bool) []Record {
	entries, _ := List(dir)
	var stopped []Record
	for _, e := range entries {
		path := base(dir, e.Kind, e.Gen)
		if !e.Alive {
			if !locked(path + ".lock") {
				_ = os.Remove(path + ".json")
				_ = os.Remove(path + ".epochs.json")
				_ = os.Remove(path + ".lock")
			}
			continue
		}
		if keep != nil && keep(e.Record) {
			continue
		}
		if e.same() {
			_ = osproc.StopGroup(e.PID, false)
			stopped = append(stopped, e.Record)
		}
	}
	bad, _ := filepath.Glob(filepath.Join(dir, "bad-*")) // what builds before the paced starts wrote and never read again
	for _, mark := range bad {
		_ = os.Remove(mark)
	}
	locks, _ := filepath.Glob(filepath.Join(dir, "*.lock"))
	for _, l := range locks { // a lock whose record is gone and nobody holds: a runner that ended uncleanly
		if _, err := os.Stat(strings.TrimSuffix(l, ".lock") + ".json"); errors.Is(err, os.ErrNotExist) && !locked(l) {
			_ = os.Remove(l)
		}
	}
	return stopped
}

// Verify matches a runtime to its runner lease, including kinds absent from this build that still need to drain.
func Verify(socketDir, kind, instance string, pid int) *Record {
	if pid <= 0 || !Rejoins(kind) {
		return nil
	}
	if rec := Find(Dir(socketDir), kind, instance); rec != nil && rec.PID == pid {
		return rec
	}
	return nil
}

// EpochsPath is where the host keeps the tool catalog epochs of a runner's sessions (sessiontools.Epochs), so the
// tickets of its managed sessions hold across the host's restarts as its other tickets do.
func EpochsPath(dir string, r Record) string { return base(dir, r.Kind, r.Gen) + ".epochs.json" }

// LoadEpochs reads what SaveEpochs kept; nothing for a file that is missing or unreadable.
func LoadEpochs(path string) map[string]sessiontools.EpochState {
	var out map[string]sessiontools.EpochState
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

// SaveEpochs keeps a runner's session epochs (0600, replaced whole).
func SaveEpochs(path string, epochs map[string]sessiontools.EpochState) {
	raw, err := json.Marshal(epochs)
	if err != nil {
		return
	}
	if err := os.WriteFile(path+".tmp", raw, 0o600); err == nil {
		_ = os.Rename(path+".tmp", path)
	}
}

// Gone verifies that no runner of kind still holds the named registration.
// List is a best-effort inventory. A missing or unreadable record beside a
// held lease cannot authorize a new writer.
func Gone(dir, kind string, born int64) bool {
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasPrefix(name, kind+"-") || !strings.HasSuffix(name, ".lock") {
			continue
		}
		path := filepath.Join(dir, name)
		f, err := link.LockFileHandle(path, false)
		if err == nil {
			f.Close()
			continue
		}
		if !errors.Is(err, link.ErrLocked) {
			return false
		}
		raw, err := os.ReadFile(strings.TrimSuffix(path, ".lock") + ".json")
		var r Record
		if err != nil || json.Unmarshal(raw, &r) != nil || r.At.IsZero() || r.Kind != kind || r.Kind+"-"+r.Gen+".lock" != name || r.At.UnixNano() == born {
			return false
		}
	}
	return true
}
