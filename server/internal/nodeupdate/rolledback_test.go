package nodeupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A rollback leaves the old process running with its accepted upload: it must take the next update, and only once the
// watchdog is done with this one.
func TestAnUpdateMayBeginAfterTheLastOneWasRolledBack(t *testing.T) {
	m, data, _ := testManager(t)
	accepted := &upload{ID: "accepted", Spec: spec(data, "next"), InstalledPath: m.exe, At: time.Now(), Accepted: true, Marked: true}
	m.upload = accepted
	if err := os.WriteFile(markerPath(m.exe), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	next := spec(append([]byte("another build "), data...), "newer")
	if _, err := m.Begin(next); err == nil || m.upload != accepted {
		t.Fatalf("began while the watchdog still answers for the last update: %v", err)
	}
	if err := os.Remove(markerPath(m.exe)); err != nil { // the watchdog put the old build back
		t.Fatal(err)
	}
	if _, err := m.Commit(context.Background(), "accepted", nil); err == nil {
		t.Fatal("a rolled back update still answers that it was accepted")
	}
	if b, err := m.Begin(next); err != nil || b.ID == "accepted" || b.Offset != 0 {
		t.Fatalf("Begin after the rollback = %+v, %v", b, err)
	}
}

// A commit that only reloads what is installed has no marker, so nothing says it was rolled back.
func TestACommitIsMarkedOnlyWithItsMarker(t *testing.T) {
	m, data, _ := testManager(t)
	if _, err := processStart(os.Getpid()); err != nil {
		t.Skipf("a commit records this process's start time, which cannot be read here: %v", err)
	}
	id := receive(t, m, data, spec(data, "next"))
	if _, err := m.Commit(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	if !m.upload.Accepted || !m.upload.Marked || !updatePending(m.exe) {
		t.Fatalf("accepted %v, marked %v, marker %v", m.upload.Accepted, m.upload.Marked, updatePending(m.exe))
	}
}

func TestABackupIsKeptOnlyWhileItsMarkerIs(t *testing.T) {
	m, _, _ := testManager(t)
	stale, fresh := backupPath(m.exe, "stale"), backupPath(m.exe, "fresh")
	for _, path := range []string{stale, fresh, markerPath(m.exe)} {
		if err := os.WriteFile(path, []byte("{}"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * UploadTTL)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	left := func() int {
		if err := m.cleanStaleStages(""); err != nil {
			t.Fatal(err)
		}
		paths, err := filepath.Glob(filepath.Join(filepath.Dir(m.exe), "*.node-update-backup-*"))
		if err != nil {
			t.Fatal(err)
		}
		return len(paths)
	}
	if n := left(); n != 2 {
		t.Fatalf("%d backups left while an update is pending, want both", n)
	}
	if err := os.Remove(markerPath(m.exe)); err != nil {
		t.Fatal(err)
	}
	if n := left(); n != 1 {
		t.Fatalf("%d backups left, want the fresh one", n)
	}
}

// The marker's deadline is wall time. A laptop that slept through it has not given the new version its time yet.
func TestTheWatchdogDoesNotCountTheTimeAsleep(t *testing.T) {
	m, data, _ := testManager(t)
	old := hash(t, m.exe)
	id := receive(t, m, data, spec(data, "next"))
	if _, err := m.Commit(t.Context(), id, nil); err != nil {
		t.Fatal(err)
	}
	p, err := loadPending(markerPath(m.exe))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Round(0)
	p.PID, p.ProcessStart, p.ProcessPrecise = 1<<30, "gone", "" // nothing to stop
	p.Deadline = start.Add(2 * time.Minute)
	if err := savePending(p); err != nil {
		t.Fatal(err)
	}
	const night = 10 * time.Hour
	next, reads := hash(t, m.exe), 0
	clock := func() (time.Time, time.Duration) {
		reads++
		switch reads {
		case 1:
			return start, 0
		case 2: // it woke, a second of its own time later
			return start.Add(night + time.Second), time.Second
		}
		if reads == 3 {
			now, err := loadPending(markerPath(m.exe))
			if err != nil || hash(t, m.exe) != next || !now.Deadline.Equal(start.Add(night+2*time.Minute)) {
				t.Errorf("on waking: deadline %v (%v), want the two minutes kept", now.Deadline, err)
			}
		}
		return start.Add(night + 3*time.Minute), 3 * time.Minute // awake past the deadline: now it goes back
	}
	if err := watch(t.Context(), markerPath(m.exe), id, nil, clock); err != nil {
		t.Fatal(err)
	}
	if reads != 3 || hash(t, m.exe) != old {
		t.Fatalf("after %d looks the program is not the old one again", reads)
	}
}

// An update whose bytes were installed already leaves no marker. It must not hold the next build back once its reload
// was refused or another file is in place.
func TestAnUpdateMayBeginAfterAReloadThatIsOver(t *testing.T) {
	for _, over := range []string{"", "refused", "replaced"} {
		m, data, _ := testManager(t)
		installed, err := os.Stat(m.exe)
		if err != nil {
			t.Fatal(err)
		}
		m.upload = &upload{ID: "accepted", Spec: spec(data, "next"), InstalledPath: m.exe, Installed: installed, At: time.Now(), Accepted: true, Restarted: true}
		switch over {
		case "refused":
			m.PreflightFailed("accepted", errors.New("preflight failed"))
		case "replaced":
			if err := os.Rename(m.exe, m.exe+".aside"); err != nil {
				t.Fatal(err)
			}
			if err := copyFile(m.exe+".aside", m.exe); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := m.Begin(spec(append([]byte("another build "), data...), "newer")); (err == nil) != (over != "") {
			t.Errorf("reload %q: beginning another build: %v", over, err)
		}
	}
}
