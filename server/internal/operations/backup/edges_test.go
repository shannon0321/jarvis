package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCreateSnapshotsWhileDatabaseIsActive(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	fixture.backend.active["hub:"+fixture.hub.Database] = 1
	if _, err := fixture.operator().Create(t.Context(), fixture.options()); err != nil {
		fatal(t, err)
	}
}

func TestInterruptedRestoreRollsBack(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	fixture.mutate(t)
	fixture.backend.failInstallPart = "manager"
	fixture.backend.installErr = context.Canceled
	_, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
	if !errors.Is(err, context.Canceled) {
		fatalf(t, "restore interruption = %v", err)
	}
	if got := fixture.backend.server(fixture.hub)[fixture.hub.Database].dump; got != "hub-two" {
		fatalf(t, "hub was not rolled back after interruption: %q", got)
	}
	if got := fixture.backend.server(fixture.manager)[fixture.manager.Database].dump; got != "manager-two" {
		fatalf(t, "manager was not rolled back after interruption: %q", got)
	}
	raw, _ := os.ReadFile(filepath.Join(fixture.home, "skills", "facts", "note.md"))
	if string(raw) != "changed knowledge" {
		fatalf(t, "files were not rolled back after interruption: %q", raw)
	}
	assertNoTemporaryDatabases(t, fixture.backend)
}

func TestExternallyHostedBuiltinIsOutOfScope(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	writeFixtureFile(t, filepath.Join(fixture.home, "hub.json"), []byte(`{"database_url":"`+fixture.hub.URL+`","assistant":{"external":true}}`))
	_, _, err := Discover(Options{Home: fixture.home})
	if err == nil || !strings.Contains(err.Error(), "outside this backup's scope") {
		fatalf(t, "external built-in discovery = %v", err)
	}
}

func TestVerifyAndRestoreCanDiscoverFromBundleAlone(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	emptyHome := filepath.Join(t.TempDir(), "new-runtime")
	if _, err := operator.Verify(context.Background(), Options{Home: emptyHome, Bundle: fixture.output}); err != nil {
		fatal(t, err)
	}
	result, err := operator.Restore(context.Background(), Options{Home: emptyHome, Bundle: fixture.output, WritesQuiesced: true})
	if err != nil {
		fatal(t, err)
	}
	if !result.Restored {
		fatal(t, "bare restore did not complete")
	}
	raw, err := os.ReadFile(filepath.Join(emptyHome, "hub.json"))
	if err != nil || !bytes.Contains(raw, []byte("hub-token-secret")) {
		fatalf(t, "bare restored hub.json = %q, %v", raw, err)
	}
	assertNoTemporaryDatabases(t, fixture.backend)
}

func TestManifestRejectsMismatchedBundledKey(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	if _, err := fixture.operator().Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	manifest, _, err := readBundleManifest(fixture.output)
	if err != nil {
		fatal(t, err)
	}
	manifest.ManagerKeyFingerprint = strings.Repeat("0", 32)
	if err := manifest.validate(); err == nil || !strings.Contains(err.Error(), "do not match") {
		fatalf(t, "mismatched manifest key = %v", err)
	}
}

func TestManifestContainsFingerprintsNotKeyMaterial(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	if _, err := fixture.operator().Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	manifest, _, err := readBundleManifest(fixture.output)
	if err != nil {
		fatal(t, err)
	}
	if bytes.Contains(manifestJSON(t, fixture.output), fixture.managerKey) {
		fatal(t, "manifest contains manager key bytes")
	}
	if manifest.ManagerKeyFingerprint == string(fixture.managerKey) {
		fatal(t, "manifest stores the key rather than its fingerprint")
	}
}

func manifestJSON(t *testing.T, bundle string) []byte {
	t.Helper()
	manifest, _, err := readBundleManifest(bundle)
	if err != nil {
		fatal(t, err)
	}
	staging := t.TempDir()
	if err := extractBundle(bundle, staging, manifest); err != nil {
		fatal(t, err)
	}
	raw, err := os.ReadFile(filepath.Join(staging, manifestPath))
	if err != nil {
		fatal(t, err)
	}
	return raw
}

// Without usable pg_dump/pg_restore every command stops before it touches the
// bundle, the files or the databases.
// A bundle from a non-Docker install has no docker/db-password. Restoring it on
// a Docker install must keep that file: the database role's password is not
// part of the bundle, and the file is how the containers authenticate.
func TestRestoreKeepsDockerPasswordFileAbsentFromBundle(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	password := filepath.Join(fixture.home, "docker", "db-password")
	writeFixtureFile(t, password, []byte("compose-password"))
	if _, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true}); err != nil {
		fatal(t, err)
	}
	raw, err := os.ReadFile(password)
	if err != nil || string(raw) != "compose-password" {
		fatalf(t, "docker/db-password after restore = %q, %v", raw, err)
	}
}

func restoreWithFault(t *testing.T, fixture *backupFixture, fault string) (Result, error) {
	t.Helper()
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	fixture.mutate(t)
	fixture.backend.dropped = nil // only what the restore drops counts
	fixture.backend.commitThenFail = fault
	result, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
	if !fixture.backend.commitThenFired {
		fatal(t, "the fault was never injected")
	}
	return result, err
}

func assertNothingDropped(t *testing.T, fixture *backupFixture, tolerated ...string) {
	t.Helper()
	for _, name := range fixture.backend.dropped {
		ok := false
		for _, prefix := range tolerated {
			ok = ok || strings.HasPrefix(name, prefix)
		}
		if !ok {
			errorf(t, "database %s was dropped after an uncertain rename", name)
		}
	}
}

// When the server cannot be asked whether the rename committed, it is taken to
// have: the undo runs, and nothing is dropped.
func TestRenameCheckFailureIsNotTakenForNotCommitted(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	fixture.backend.existsErr = true
	_, err := restoreWithFault(t, fixture, "manager:install")
	if err == nil {
		fatal(t, "restore succeeded")
	}
	if got := fixture.backend.server(fixture.manager)[fixture.manager.Database]; got == nil || got.dump != "manager-two" {
		fatalf(t, "manager after rollback = %+v", got)
	}
	if got := fixture.backend.server(fixture.hub)[fixture.hub.Database]; got == nil || got.dump != "hub-two" {
		fatalf(t, "hub after rollback = %+v", got)
	}
	assertNothingDropped(t, fixture, "persona_staged_") // undone, so the staged copies are the ones to discard
}

// Both names existing, or neither, is not "the rename did not happen": nothing
// is dropped, the previous database stays, and the operator is told which
// staged database may remain.
func TestAmbiguousRenameStateDropsNothing(t *testing.T) {
	for _, shape := range []string{"both", "neither"} {
		t.Run(shape, func(t *testing.T) {
			fixture := newBackupFixture(t, "persona_manager")
			fixture.backend.faultShape = shape
			_, err := restoreWithFault(t, fixture, "manager:install")
			if err == nil {
				fatal(t, "restore succeeded")
			}
			assertNothingDropped(t, fixture, "persona_staged_h_")
			found := false
			for name, database := range fixture.backend.server(fixture.manager) {
				if strings.HasPrefix(name, "persona_previous_m_") && database.dump == "manager-two" {
					found = true
				}
				if database.dump == "manager-two" && !strings.HasPrefix(name, "persona_previous_m_") && name != fixture.manager.Database {
					errorf(t, "unexpected copy of the previous database under %s", name)
				}
			}
			if shape == "both" && !strings.Contains(err.Error(), "persona_staged_m_") {
				errorf(t, "the error does not name the staged database that may remain: %v", err)
			}
			if !found && fixture.backend.server(fixture.manager)[fixture.manager.Database] == nil {
				errorf(t, "the previous manager database is gone: %v", fixture.backend.server(fixture.manager))
			}
		})
	}
}

// The server stays unreachable after an install rename committed: nothing can
// be undone. Files must then stay consistent with the databases that are live,
// and the error must say where the previous databases and files are.
func TestUnreachableServerAfterCommitKeepsFilesAndNamesThePreviousState(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	fixture.backend.down = true
	_, err := restoreWithFault(t, fixture, "manager:install")
	if err == nil {
		fatal(t, "restore succeeded")
	}
	raw, _ := os.ReadFile(filepath.Join(fixture.home, "skills", "facts", "note.md"))
	if string(raw) != "original knowledge" {
		errorf(t, "files were rolled back under databases that stayed restored: %q", raw)
	}
	for _, part := range []Target{fixture.hub, fixture.manager} {
		for name, database := range fixture.backend.server(part) {
			if strings.HasPrefix(name, "persona_previous_") && !strings.Contains(err.Error(), name) {
				errorf(t, "the error does not name the previous database %s (%s): %v", name, database.dump, err)
			}
		}
	}
	for _, wanted := range []string{"persona_previous_h_", "persona_previous_m_", "previous runtime files", "restore"} {
		if !strings.Contains(err.Error(), wanted) {
			errorf(t, "the error lacks %q: %v", wanted, err)
		}
	}
	assertNothingDropped(t, fixture, "persona_staged_h_")
}

// An output inside a tree the backup collects (the runtime
// directories) would be copied into itself with its staging directory.
func TestCreateRefusesAnOutputInsideACollectedTree(t *testing.T) {
	for _, inside := range []string{"skills/backups", "managers/assistant/out", "extensions/out", "skills"} {
		t.Run(inside, func(t *testing.T) {
			fixture := newBackupFixture(t, "persona_manager")
			opts := fixture.options()
			opts.Output = filepath.Join(fixture.home, filepath.FromSlash(inside), "install.backup")
			_, err := fixture.operator().Create(context.Background(), opts)
			if err == nil || !strings.Contains(err.Error(), "inside") {
				fatalf(t, "create = %v", err)
			}
			if _, statErr := os.Stat(filepath.Dir(opts.Output)); statErr == nil && inside != "managers/assistant/out" && inside != "skills" && inside != "skills/backups" {
				errorf(t, "the output directory was created: %v", statErr)
			}
			entries, _ := filepath.Glob(filepath.Join(fixture.home, filepath.FromSlash(inside), ".persona-backup-*"))
			if len(entries) != 0 {
				errorf(t, "staging left behind: %v", entries)
			}
		})
	}
}

// Outside the collected trees (including a sibling that merely shares a prefix)
// the output is fine, even inside the runtime directory.
func TestCreateAllowsAnOutputBesideTheCollectedTrees(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	for _, dir := range []string{"backups", "data-old"} {
		opts := fixture.options()
		opts.Output = filepath.Join(fixture.home, dir, "install.backup")
		if _, err := fixture.operator().Create(context.Background(), opts); err != nil {
			errorf(t, "create into %s: %v", dir, err)
		}
	}
}

// A restore of a bundle with docker/db-password onto an install that already
// has one keeps the install's: the role's password is not part of the bundle,
// and a Compose cluster only accepts the one its own file names.
func TestRestoreKeepsTheExistingDockerPasswordFile(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	password := filepath.Join(fixture.home, "docker", "db-password")
	writeFixtureFile(t, password, []byte("old-cluster-password"))
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	writeFixtureFile(t, password, []byte("new-cluster-password"))
	result, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
	if err != nil {
		fatal(t, err)
	}
	raw, _ := os.ReadFile(password)
	if string(raw) != "new-cluster-password" {
		fatalf(t, "docker/db-password after restore = %q", raw)
	}
	if !result.KeptDockerPassword {
		errorT(t, "the result does not report the kept password file")
	}
	if err := os.Remove(password); err != nil {
		fatal(t, err)
	}
	fixture.mutate(t)
	result, err = operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
	if err != nil {
		fatal(t, err)
	}
	raw, _ = os.ReadFile(password)
	if string(raw) != "old-cluster-password" {
		fatalf(t, "an absent docker/db-password was not restored from the bundle: %q", raw)
	}
	if result.KeptDockerPassword {
		errorT(t, "the result reports a kept password file, but the bundle's copy was installed")
	}
}

// Neither the bundle nor the install has the file: nothing was kept.
func TestRestoreWithoutAnyDockerPasswordFileReportsNothingKept(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	result, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
	if err != nil {
		fatal(t, err)
	}
	if result.KeptDockerPassword {
		errorT(t, "the result reports a kept password file")
	}
	if _, err := os.Stat(filepath.Join(fixture.home, "docker", "db-password")); !errors.Is(err, os.ErrNotExist) {
		errorf(t, "a password file appeared: %v", err)
	}
}

func readNote(t *testing.T, fixture *backupFixture) string {
	t.Helper()
	raw, _ := os.ReadFile(filepath.Join(fixture.home, "skills", "facts", "note.md"))
	return string(raw)
}

func assertDatabases(t *testing.T, fixture *backupFixture, hub, manager string) {
	t.Helper()
	if got := fixture.backend.server(fixture.hub)[fixture.hub.Database]; got == nil || got.dump != hub {
		errorf(t, "hub database = %+v, want %s", got, hub)
	}
	if got := fixture.backend.server(fixture.manager)[fixture.manager.Database]; got == nil || got.dump != manager {
		errorf(t, "manager database = %+v, want %s", got, manager)
	}
}

// The server dies before the first rename took effect: no bundle database can
// be live, so the files go back, and nothing is claimed about a previous
// database that was never made.
func TestServerDownBeforeTheFirstRenameRollsFilesBack(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	fixture.mutate(t)
	fixture.backend.preCommit, fixture.backend.preCommitDown = "hub:previous", true
	_, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
	if err == nil || !strings.Contains(err.Error(), "injected failure before") {
		fatalf(t, "restore error = %v", err)
	}
	if got := readNote(t, fixture); got != "changed knowledge" {
		errorf(t, "files were kept under databases that are the install's own: %q", got)
	}
	if strings.Contains(err.Error(), "left as restored") || strings.Contains(err.Error(), "by hand") {
		errorf(t, "the error claims bundle databases may be live: %v", err)
	}
	assertDatabases(t, fixture, "hub-two", "manager-two")
}

// One existence check fails briefly while the server is back for the undo.
func TestBriefExistenceFailureDoesNotKeepBundleFiles(t *testing.T) {
	for _, fault := range []string{"previous", "install"} {
		t.Run(fault, func(t *testing.T) {
			fixture := newBackupFixture(t, "persona_manager")
			fixture.backend.armExistsFailures = 1
			operator := fixture.operator()
			if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
				fatal(t, err)
			}
			fixture.mutate(t)
			fixture.backend.dropped = nil
			if fault == "previous" {
				fixture.backend.preCommit = "hub:previous"
			} else {
				fixture.backend.failInstallPart = "manager"
			}
			_, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
			if err == nil || !strings.Contains(err.Error(), "injected") {
				fatalf(t, "restore error = %v", err)
			}
			if got := readNote(t, fixture); got != "changed knowledge" {
				errorf(t, "files were kept although no bundle database is live: %q", got)
			}
			if strings.Contains(err.Error(), "left as restored") {
				errorf(t, "the error claims bundle databases may be live: %v", err)
			}
			if fault == "previous" && strings.Contains(err.Error(), "persona_previous_") {
				errorf(t, "the error names a previous database that was never made: %v", err)
			}
			assertDatabases(t, fixture, "hub-two", "manager-two")
			assertNothingDropped(t, fixture, "persona_staged_")
			assertNoTemporaryDatabases(t, fixture.backend) // the stage that never got installed is discarded
		})
	}
}

// The undo of the manager works and the hub's does not: a bundle database is
// live (the hub's), so the files stay as restored, and only the previous
// database still parked is named.
func TestPartialUndoKeepsFilesAndNamesOnlyWhatIsStillParked(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	fixture.backend.failUndoPart = "hub"
	_, err := restoreWithFault(t, fixture, "manager:install")
	if err == nil {
		fatal(t, "restore succeeded")
	}
	if got := readNote(t, fixture); got != "original knowledge" {
		errorf(t, "files were rolled back under a live bundle database: %q", got)
	}
	assertDatabases(t, fixture, "hub-one", "manager-two") // the hub is the bundle's; the manager was put back
	var hubPrevious, managerPrevious string
	for name := range fixture.backend.server(fixture.hub) {
		if strings.HasPrefix(name, "persona_previous_h_") {
			hubPrevious = name
		}
	}
	for name := range fixture.backend.server(fixture.manager) {
		if strings.HasPrefix(name, "persona_previous_m_") {
			managerPrevious = name
		}
	}
	if hubPrevious == "" || !strings.Contains(err.Error(), "Previous hub database: "+hubPrevious) {
		errorf(t, "the error does not name the hub's previous database %q: %v", hubPrevious, err)
	}
	if managerPrevious != "" {
		errorf(t, "the manager's previous database was not renamed back: %s", managerPrevious)
	}
	if !strings.Contains(err.Error(), "previous built-in manager database: (none)") {
		errorf(t, "the error names a manager database that was already put back: %v", err)
	}
}

// The destination's existence check failing is no evidence that the rename did
// not happen.
func TestDestinationCheckFailureIsNotTakenForNotCommitted(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	fixture.backend.existsErrName = fixture.manager.Database
	_, err := restoreWithFault(t, fixture, "manager:install")
	if err == nil {
		fatal(t, "restore succeeded")
	}
	assertDatabases(t, fixture, "hub-two", "manager-two")
	if got := readNote(t, fixture); got != "changed knowledge" {
		errorf(t, "files = %q", got)
	}
}

// The refusal sees through symlinks: an output reached through a link into a
// collected directory, and a collected directory that is itself a link, are
// inside the collected tree.
func TestOutputRefusalResolvesSymlinks(t *testing.T) {
	for _, shape := range []string{"link-to-collected-dir", "collected-dir-is-link"} {
		t.Run(shape, func(t *testing.T) {
			fixture := newBackupFixture(t, "persona_manager")
			outside := t.TempDir()
			var output string
			switch shape {
			case "link-to-collected-dir":
				link := filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(filepath.Join(fixture.home, "skills"), link); err != nil {
					skip(t, "symlinks unavailable: ", err)
				}
				output = filepath.Join(link, "x.backup")
			case "collected-dir-is-link":
				if err := os.Symlink(outside, filepath.Join(fixture.home, "skills")); err != nil {
					skip(t, "symlinks unavailable: ", err)
				}
				output = filepath.Join(outside, "x.backup")
			}
			opts := fixture.options()
			opts.Output = output
			_, err := fixture.operator().Create(context.Background(), opts)
			if err == nil || !strings.Contains(err.Error(), "inside") {
				fatalf(t, "create = %v", err)
			}
			if entries, _ := filepath.Glob(filepath.Join(filepath.Dir(output), ".persona-backup-*")); len(entries) != 0 {
				errorf(t, "staging left behind: %v", entries)
			}
		})
	}
}

// The aside rename worked, the install rename failed without happening, the
// check of it failed and so did the re-check: the install is taken for
// committed. The previous database then renames back, which proves the target
// name was free, so no bundle database is live and the files must go back.
func TestSuccessfulPreviousUndoProvesNoBundleDatabaseIsLive(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	fixture.mutate(t)
	fixture.backend.failInstallPart = "manager"
	fixture.backend.armExistsFailures = 2 // the commit check and the re-check
	_, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
	if err == nil || !strings.Contains(err.Error(), "injected") {
		fatalf(t, "restore error = %v", err)
	}
	if got := readNote(t, fixture); got != "changed knowledge" {
		errorf(t, "files were kept although both live databases are the install's own: %q", got)
	}
	if strings.Contains(err.Error(), "may be live") {
		errorf(t, "the error claims a bundle database may be live: %v", err)
	}
	assertDatabases(t, fixture, "hub-two", "manager-two")
	assertNoTemporaryDatabases(t, fixture.backend) // and the stage is not left behind
}

// A successfully undone install is no longer installed, even when another part
// of the undo failed. The hub has no previous database in the second case, so
// nothing but the undo of its install can clear it.
func TestUndoneInstallIsNotCountedAsLive(t *testing.T) {
	for _, hubExisted := range []bool{true, false} {
		t.Run(fmt.Sprintf("hub-existed=%v", hubExisted), func(t *testing.T) {
			fixture := newBackupFixture(t, "persona_manager")
			operator := fixture.operator()
			if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
				fatal(t, err)
			}
			fixture.mutate(t)
			if !hubExisted {
				delete(fixture.backend.server(fixture.hub), fixture.hub.Database)
			}
			// The manager's aside rename fails without happening and both of its
			// checks fail, so its undo cannot tell; the hub's install is undone fine.
			fixture.backend.preCommit, fixture.backend.armExistsFailures = "manager:previous", 2
			_, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
			if err == nil || !strings.Contains(err.Error(), "injected") {
				fatalf(t, "restore error = %v", err)
			}
			if got := readNote(t, fixture); got != "changed knowledge" {
				errorf(t, "files were kept although no bundle database is live: %q", got)
			}
			if hubExisted {
				assertDatabases(t, fixture, "hub-two", "manager-two")
			} else if got := fixture.backend.server(fixture.manager)[fixture.manager.Database]; got == nil || got.dump != "manager-two" {
				errorf(t, "manager database = %+v", got)
			}
		})
	}
}

// A previous database whose existence cannot be checked is not taken for
// absent: it stays named, so the operator can find it.
func TestParkedDatabaseWhoseCheckFailsStaysNamed(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	fixture.backend.failUndoPart = "manager"
	fixture.backend.existsErrPrefix = "persona_previous_m_"
	_, err := restoreWithFault(t, fixture, "manager:install")
	if err == nil {
		fatal(t, "restore succeeded")
	}
	parked := ""
	for name := range fixture.backend.server(fixture.manager) {
		if strings.HasPrefix(name, "persona_previous_m_") {
			parked = name
		}
	}
	if parked == "" {
		fatal(t, "no previous manager database is parked")
	}
	if !strings.Contains(err.Error(), "previous built-in manager database: "+parked) {
		errorf(t, "the parked database %s is not named: %v", parked, err)
	}
}

// What the swap knows only narrows on established facts: a check that fails,
// or a rename that reports an error, rules nothing out; a rename that works
// rules out every layout it could not have been done from.
func TestSwapKnowledgeNarrowsOnlyOnEstablishedFacts(t *testing.T) {
	installing := knowing(func(l layout) bool { return l == layout{atAside, atStage} })
	unknown := installing.renamed(atStage, atTarget, errors.New("connection lost"))
	if unknown != installing|knowing(func(l layout) bool { return l == layout{atAside, atTarget} }) {
		fatalf(t, "an install rename that reports an error leaves %b", unknown)
	}
	if got := installing.renamed(atStage, atTarget, nil); !got.surely(bundleAt(atTarget)) {
		errorf(t, "an install rename that works leaves %b", got)
	}
	// Putting the previous database back works only if the name was free: no
	// bundle database can be installed under it.
	if got := unknown.renamed(atAside, atTarget, nil); !got.surely(back) {
		errorf(t, "a previous database renamed back leaves %b", got)
	}
	// Renamed back with an error: then the staged copy existing proves the
	// install never happened, and the target existing that the original is back.
	maybe := unknown.renamed(atAside, atTarget, errors.New("connection lost"))
	if !maybe.may(bundleAt(atTarget)) || !maybe.may(back) {
		fatalf(t, "a rename back that reports an error leaves %b", maybe)
	}
	if got := maybe.observed(atStage, true).observed(atTarget, true); !got.surely(back) {
		errorf(t, "staged copy and target present leave %b", got)
	}
	if got := maybe.observed(atStage, true); !got.surely(bundleAt(atStage)) || !got.unsure(originalAt(atAside)) {
		errorf(t, "the staged copy present leaves %b", got)
	}
	// A failed check is not an observation: probe leaves the knowledge alone.
	fixture := newBackupFixture(t, "persona_manager")
	part := &swapPart{target: fixture.hub, label: "hub", stage: "persona_staged_h_x", aside: "persona_previous_h_x", known: maybe}
	fixture.backend.existsFailures = 3
	fixture.operator().probe(part, false)
	if part.known != maybe || part.confused {
		errorf(t, "failed checks changed the knowledge to %b", part.known)
	}
	// A result no layout explains is not trusted either.
	part.learn(maybe.observed(atStage, false).observed(atTarget, false).observed(atAside, false))
	if !part.confused || !part.known.may(bundleAt(atTarget)) || !part.known.may(originalAt(atAside)) {
		errorf(t, "a contradiction leaves %b (confused %v)", part.known, part.confused)
	}
}

// A staged copy that cannot be dropped when the restore fails before the swap
// is named, so it can be dropped by hand.
func TestStagedCopyLeftBeforeTheSwapIsNamed(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	fixture.mutate(t)
	fixture.backend.restoreErr, fixture.backend.restorePart = errors.New("injected manager restore failure"), "manager"
	backend := &scriptedBackend{fakeBackend: fixture.backend}
	backend.decide = func(op, from, to string) int {
		if op == "drop" && strings.HasPrefix(from, "persona_staged_h_") {
			return callFails
		}
		return callWorks
	}
	_, err := (&Operator{backend: backend, now: time.Now, random: rand.Reader}).Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true})
	if err == nil || !strings.Contains(err.Error(), "injected manager restore failure") {
		fatalf(t, "restore error = %v", err)
	}
	left := 0
	for name := range fixture.backend.server(fixture.hub) {
		if strings.HasPrefix(name, "persona_staged_") {
			left++
			if !strings.Contains(err.Error(), name) {
				errorf(t, "the staged copy %s is left and not named: %v", name, err)
			}
		}
	}
	if left != 1 {
		errorf(t, "%d staged copies are left, want the hub's only", left)
	}
	assertDatabases(t, fixture, "hub-two", "manager-two")
	if got := readNote(t, fixture); got != "changed knowledge" {
		errorf(t, "files = %q", got)
	}
}
