package backup

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

// A password given as a URL query parameter is what pgx authenticates with; the
// command-line clients must receive the same password, still only through the
// environment.
// User files in skills and extensions are content, not runtime state:
// names that look like logs or lock files must survive a create/restore round
// trip. Runtime artifacts in the manager's own directory are still skipped.
func TestUserFilesWithRuntimeLookingNamesAreBackedUp(t *testing.T) {
	fixture := newBackupFixture(t, "persona_manager")
	userFiles := []string{
		filepath.Join("skills", "meeting.log"),
		filepath.Join("skills", "project", "yarn.lock"),
		filepath.Join("skills", "notes.pid"),
		filepath.Join("skills", "draft.tmp-1"),
		filepath.Join("skills", "example", "uv.lock"),
		filepath.Join("extensions", "example", "Cargo.lock"),
	}
	for _, name := range userFiles {
		writeFixtureFile(t, filepath.Join(fixture.home, name), []byte("user content "+name))
	}
	writeFixtureFile(t, filepath.Join(fixture.home, "managers", "assistant", "manager.lock"), []byte("runtime lock"))
	if runtime.GOOS != "windows" {
		t.Chdir(filepath.Join(fixture.home, "extensions", "example"))
		listener, err := net.Listen("unix", "run.sock")
		if err != nil {
			fatal(t, err)
		}
		defer listener.Close()
	}
	operator := fixture.operator()
	if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
		fatal(t, err)
	}
	manifest, _, err := readBundleManifest(fixture.output)
	if err != nil {
		fatal(t, err)
	}
	for _, entry := range manifest.Files {
		if strings.HasSuffix(entry.Path, "manager.lock") || strings.HasSuffix(entry.Path, "run.sock") {
			errorf(t, "runtime artifact %s was backed up", entry.Path)
		}
	}
	for _, name := range userFiles {
		if err := os.Remove(filepath.Join(fixture.home, name)); err != nil {
			fatal(t, err)
		}
	}
	if _, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true}); err != nil {
		fatal(t, err)
	}
	for _, name := range userFiles {
		raw, err := os.ReadFile(filepath.Join(fixture.home, name))
		if err != nil || string(raw) != "user content "+name {
			errorf(t, "%s after restore = %q, %v", name, raw, err)
		}
	}
}

// Before its first key rotation the built-in manager's database has no
// sealing_key record. Verification must then prove the bundled key opens the
// sealed values instead of treating the missing record as a wildcard.
func TestUnrecordedManagerKeyIsCheckedAgainstSealedValues(t *testing.T) {
	sealWith := func(t *testing.T, key []byte) string {
		t.Helper()
		sealed, err := secretkey.SealWith(key, "provider token")
		if err != nil {
			fatal(t, err)
		}
		return sealed
	}
	unrecorded := func(fixture *backupFixture, values ...string) {
		identity := fixture.backend.identities["manager-one"]
		identity.SealingKey = ""
		identity.SealedValues = values
		fixture.backend.identities["manager-one"] = identity
		fixture.backend.add(fixture.manager, fixture.manager.Database, "manager-one")
	}

	t.Run("mismatched key is refused", func(t *testing.T) {
		fixture := newBackupFixture(t, "persona_manager")
		unrecorded(fixture, sealWith(t, bytes.Repeat([]byte{9}, secretkey.Size)))
		_, err := fixture.operator().Create(context.Background(), fixture.options())
		if err == nil || !strings.Contains(err.Error(), "secret.key") {
			fatalf(t, "create with a key that opens no sealed value = %v", err)
		}
		if _, statErr := os.Stat(fixture.output); statErr == nil {
			fatal(t, "an unverifiable bundle was published")
		}
		assertNoTemporaryDatabases(t, fixture.backend)
	})

	t.Run("current or kept key is accepted", func(t *testing.T) {
		fixture := newBackupFixture(t, "persona_manager")
		previous := bytes.Repeat([]byte{7}, secretkey.Size)
		writeFixtureFile(t, filepath.Join(fixture.home, "managers", "assistant", "secret.key.prev"), previous)
		unrecorded(fixture, sealWith(t, fixture.managerKey), sealWith(t, previous))
		operator := fixture.operator()
		if _, err := operator.Create(context.Background(), fixture.options()); err != nil {
			fatal(t, err)
		}
		if _, err := operator.Verify(context.Background(), Options{Home: fixture.home, Bundle: fixture.output}); err != nil {
			fatal(t, err)
		}
		if _, err := operator.Restore(context.Background(), Options{Home: fixture.home, Bundle: fixture.output, WritesQuiesced: true}); err != nil {
			fatal(t, err)
		}
	})

	t.Run("no sealed values needs no key proof", func(t *testing.T) {
		fixture := newBackupFixture(t, "persona_manager")
		unrecorded(fixture)
		if _, err := fixture.operator().Create(context.Background(), fixture.options()); err != nil {
			fatal(t, err)
		}
	})
}
