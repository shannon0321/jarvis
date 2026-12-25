package hub

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/update"
)

func TestDevelopmentUnknownRecoveryIsRetained(t *testing.T) {
	for _, journal := range []string{"unready", "{", "{}"} {
		t.Run(journal, func(t *testing.T) {
			h := newTestHub(t)
			u := h.upd
			p := update.Pending{FromBuild: h.build.Number, ToBuild: 2, Target: filepath.Join(t.TempDir(), "personad"),
				Development: &update.DevelopmentCandidate{Commit: strings.Repeat("a", 40)}}
			if err := os.WriteFile(p.Target, []byte("untouched"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := update.BeginDevelopmentAdoption(u.dir, p); err != nil {
				t.Fatal(err)
			}
			if journal != "unready" {
				if err := os.WriteFile(update.DevelopmentAdoptionPath(u.dir), []byte(journal), 0600); err != nil {
					t.Fatal(err)
				}
			}
			staged := u.stagedDir(p.ToBuild)
			if err := os.MkdirAll(staged, 0700); err != nil {
				t.Fatal(err)
			}
			if bootUpdater(t, u) {
				t.Fatal("unknown adoption replayed")
			}
			u.pruneDownloads(0)
			if got, _ := os.ReadFile(p.Target); string(got) != "untouched" {
				t.Fatal("unknown preimage restored")
			}
			if !u.adoptionUnresolved() {
				t.Fatal("unknown journal cleared")
			}
			if _, err := os.Stat(staged); err != nil {
				t.Fatal("unknown staging removed", err)
			}
		})
	}
}

func TestDevelopmentFailedRestoreRetainsRecovery(t *testing.T) {
	h := newTestHub(t)
	u := h.upd
	target := filepath.Join(t.TempDir(), "personad")
	p := update.Pending{FromBuild: 1, ToBuild: 2, Target: target, Prev: target + ".prev",
		Development: &update.DevelopmentCandidate{Commit: strings.Repeat("a", 40)}}
	if err := os.WriteFile(target, []byte("new program"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := update.Save(update.PendingPath(u.dir), p); err != nil {
		t.Fatal(err)
	}
	if err := update.BeginDevelopmentAdoption(u.dir, p); err != nil {
		t.Fatal(err)
	}
	staged := u.stagedDir(p.ToBuild)
	if err := os.MkdirAll(staged, 0700); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(staged, "saved-node")
	if err := os.WriteFile(artifact, []byte("verified staged package"), 0600); err != nil {
		t.Fatal(err)
	}
	u.exec = func(string) error { t.Fatal("executed after failed restore"); return nil }
	u.rollback(p, "fixture: missing preimage")
	// A refused retry of the same build also must not delete retained staging.
	u.installCandidate(context.Background(), false, &update.Published{
		Manifest: &update.Manifest{Build: p.ToBuild}, Development: p.Development})
	// A normal startup must not discard material retained by a failed restore.
	u.pruneDownloads(0)
	for _, path := range []string{update.PendingPath(u.dir), update.DevelopmentAdoptionPath(u.dir), artifact} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("lost recovery file %s: %v", filepath.Base(path), err)
		}
	}
	if _, err := os.Stat(update.RolledBackPath(u.dir)); !os.IsNotExist(err) {
		t.Fatal("reported rollback before programs were restored", err)
	}
}

func TestDevelopmentCrashRecoveryFailureBlocksAttemptedBuild(t *testing.T) {
	for _, failure := range []string{"preimage", "exec"} {
		t.Run(failure, func(t *testing.T) {
			h := newTestHub(t)
			h.build.Number = 2
			u := h.upd
			target := filepath.Join(t.TempDir(), "personad")
			p := update.Pending{FromBuild: 1, ToBuild: 2, Target: target, Prev: target + ".prev", RecoveryReady: true,
				Development: &update.DevelopmentCandidate{Commit: strings.Repeat("a", 40)}}
			if err := os.WriteFile(target, []byte("attempted program"), 0700); err != nil {
				t.Fatal(err)
			}
			if failure == "exec" {
				if err := os.WriteFile(p.Prev, []byte("previous program"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := update.BeginDevelopmentAdoption(u.dir, p); err != nil {
				t.Fatal(err)
			}
			staged := u.stagedDir(2)
			if err := os.MkdirAll(staged, 0700); err != nil {
				t.Fatal(err)
			}
			executed := false
			u.exec = func(string) error { executed = true; return fmt.Errorf("fixture exec failed") }
			if pending, err := u.boot(); pending || err == nil {
				t.Fatal("failed crash recovery allowed attempted build startup", pending, err)
			}
			if executed != (failure == "exec") {
				t.Fatal("wrong restoration/exec boundary", executed)
			}
			u.pruneDownloads(0)
			if !u.adoptionUnresolved() {
				t.Fatal("failed recovery discarded adoption journal")
			}
			if _, err := os.Stat(staged); err != nil {
				t.Fatal("failed recovery discarded staging", err)
			}
			if err := os.WriteFile(p.Prev, []byte("previous program"), 0700); err != nil {
				t.Fatal(err)
			}
			u.exec = func(string) error { return nil }
			if !bootUpdater(t, u) || u.adoptionUnresolved() {
				t.Fatal("repaired recovery could not finish")
			}
			if _, err := os.Stat(staged); !os.IsNotExist(err) {
				t.Fatal("successful recovery kept obsolete staging", err)
			}
		})
	}
}

// Most startup fixtures expect recovery to complete without an error.
func bootUpdater(t *testing.T, u *updater) bool {
	t.Helper()
	pending, err := u.boot()
	if err != nil {
		t.Fatal(err)
	}
	return pending
}

// writePrograms writes each named program of dir with its content.
func writePrograms(t *testing.T, dir string, programs map[string]string) {
	t.Helper()
	for name, content := range programs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func readPrograms(t *testing.T, dir string, names ...string) string {
	t.Helper()
	var out []string
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.TrimSpace(string(b)))
	}
	return strings.Join(out, ",")
}

// A crash between the first and the last program leaves two builds side by side. Whichever of them starts next goes back.
func TestAnInstallCutShortGoesBackWhicheverBuildStarts(t *testing.T) {
	for _, build := range []int64{1, 2} {
		t.Run(fmt.Sprint("build ", build), func(t *testing.T) {
			h := newTestHub(t)
			h.build.Number = build
			u, dir := h.upd, t.TempDir()
			writePrograms(t, dir, map[string]string{"personad": "old", "persona-hub": "old", "persona-manager": "old"})
			p := update.Pending{FromBuild: 1, ToBuild: 2, Target: filepath.Join(dir, "personad"), Installing: true,
				Programs: []update.Swapped{{Target: filepath.Join(dir, "persona-hub")}, {Target: filepath.Join(dir, "persona-manager")}}}
			if err := update.SavePreimages(&p); err != nil {
				t.Fatal(err)
			}
			if err := update.Save(update.PendingPath(u.dir), p); err != nil {
				t.Fatal(err)
			}
			writePrograms(t, dir, map[string]string{"personad": "new", "persona-hub": "new"}) // and there it stopped
			var ran []string
			u.exec = func(path string) error { ran = append(ran, path); return nil }
			if _, err := u.boot(); err != nil {
				t.Fatal(err)
			}
			if got := readPrograms(t, dir, "personad", "persona-hub", "persona-manager"); got != "old,old,old" {
				t.Fatalf("after the restart the programs are %s", got)
			}
			if (len(ran) == 1) != (build == 2) {
				t.Fatalf("build %d ran %v: only the new build has to run the old one", build, ran)
			}
			if _, err := os.Stat(update.RolledBackPath(u.dir)); err != nil || u.adoptionUnresolved() {
				t.Fatalf("the update is not over: %v", err)
			}
		})
	}
}

// The way back is on disk before the first program changes, and stays there while a program could not be put back.
func TestUpdateJournalOutlivesAnInstallThatCannotBeUndone(t *testing.T) {
	p := splitRelease(t, "persona-hub", "persona-manager")
	h, _, target, execs := updatingHub(t, p, "release")
	u, dir := h.upd, filepath.Dir(target)
	runningAs(t, h, target, "persona-hub")
	writePrograms(t, dir, map[string]string{"persona-manager": "old manager"})
	before := readPrograms(t, dir, "personad", "persona-hub", "persona-manager")
	blocked := filepath.Join(dir, "persona-manager.new") // neither the new manager nor the old one can go in place
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := u.check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := u.begin(ctx, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the failed install", func() bool { return u.view().State == "failed" })
	var journal update.Pending
	if ok, err := update.Load(update.PendingPath(u.dir), &journal); err != nil || !ok || !journal.Installing || len(journal.Programs) != 2 {
		t.Fatalf("no journal of the install: %+v (%v)", journal, err)
	}
	if err := u.begin(ctx, true); err == nil {
		waitFor(t, "the refused second install", func() bool { u.mu.Lock(); defer u.mu.Unlock(); return !u.running })
	}
	if len(execs()) != 0 {
		t.Fatalf("ran %v from a mixed install", execs())
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if _, err := u.boot(); err != nil {
		t.Fatal(err)
	}
	if got := readPrograms(t, dir, "personad", "persona-hub", "persona-manager"); got != before || u.adoptionUnresolved() {
		t.Fatalf("after the restart the programs are %q, want %q", got, before)
	}
}
