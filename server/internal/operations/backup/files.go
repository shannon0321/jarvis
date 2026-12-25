package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

var optionalRootFiles = []string{
	"secret.key.prev", "tailcat-hub.json", "apns.json", "apns_key.p8",
	"tailcat.json", "link.json", "daemons.json", "docker/db-password",
}

var optionalRuntimeDirectories = []string{"extensions", "skills", "hub.machines_kept", "tls"}

// userContentDirectories hold the owner's files (installed extensions and
// skills), copied in full: a name such as yarn.lock or
// meeting.log there is content, not a runtime artifact.
var userContentDirectories = map[string]bool{"extensions": true, "skills": true}

// collectPayload copies the runtime files into staging.
func collectPayload(home, staging string, manifest *Manifest) (err error) {
	home, err = filepath.Abs(home)
	if err != nil {
		return err
	}
	managerDir := filepath.Join(home, "managers", "assistant")
	if own := managerSecretFile(home); !samePath(own, managerconf.OwnFile(home, managerconf.SecretKey)) {
		return errors.New("the built-in manager still reads the hub's secret.key; finish its key-file migration before backup")
	}
	if err := copyTree(managerDir, filepath.Join(staging, "runtime", "managers", "assistant"), true); err != nil {
		return fmt.Errorf("collect the built-in manager files: %w", err)
	}
	manifest.RuntimeDirectories = append(manifest.RuntimeDirectories, "managers/assistant")
	if err := copyRequired(filepath.Join(home, "hub.json"), filepath.Join(staging, "runtime", "hub.json")); err != nil {
		return err
	}
	if err := copyOptional(filepath.Join(home, "secret.key"), filepath.Join(staging, "runtime", "secret.key")); err != nil {
		return err
	}
	for _, name := range optionalRootFiles {
		if err := copyOptional(filepath.Join(home, filepath.FromSlash(name)), filepath.Join(staging, "runtime", filepath.FromSlash(name))); err != nil {
			return err
		}
	}
	nextKeys, err := filepath.Glob(filepath.Join(home, "secret.key.next-*"))
	if err != nil {
		return err
	}
	for _, name := range nextKeys {
		if err := copyOptional(name, filepath.Join(staging, "runtime", filepath.Base(name))); err != nil {
			return err
		}
	}
	for _, name := range optionalRuntimeDirectories {
		source := filepath.Join(home, name)
		info, err := os.Lstat(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("runtime path %s is not a directory", name)
		}
		if err := copyTree(source, filepath.Join(staging, "runtime", name), !userContentDirectories[name]); err != nil {
			return fmt.Errorf("collect %s: %w", name, err)
		}
		manifest.RuntimeDirectories = append(manifest.RuntimeDirectories, name)
	}
	for _, required := range []string{"runtime/managers/assistant/manager.json", managerKeyPath} {
		name := filepath.Join(staging, filepath.FromSlash(required))
		if info, err := os.Lstat(name); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("required runtime file %s is missing or not regular", required)
		}
		if err := os.Chmod(name, 0o600); err != nil {
			return err
		}
	}
	hubKey, err := secretkey.ReadKey(filepath.Join(home, "secret.key"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the hub encryption key: %w", err)
	}
	managerKey, err := secretkey.ReadKey(managerSecretFile(home))
	if err != nil {
		return fmt.Errorf("read the built-in manager encryption key: %w", err)
	}
	if hubKey != nil {
		manifest.HubKeyFingerprint = secretkey.Fingerprint(hubKey)
	}
	manifest.ManagerKeyFingerprint = secretkey.Fingerprint(managerKey)
	if manifest.Manager.SealingKey != "" && manifest.Manager.SealingKey != manifest.ManagerKeyFingerprint {
		return errors.New("the built-in manager database names a different secret.key than the one on disk, usually because its key rotation is unfinished (a secret.key.next-* file is pending). " +
			"If so, start the built-in manager once so it finishes the rotation (it resumes at startup), then stop it and retry; the rotation cannot be rolled back after its commit")
	}
	return nil
}

// pathWithin reports whether child is parent or lies under it.
func pathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// pathForms are a path as given and with the symbolic links of its longest
// existing prefix resolved.
func pathForms(name string) []string {
	return []string{filepath.Clean(name), resolveExisting(name)}
}

func managerSecretFile(home string) string {
	return filepath.Join(home, "managers", "assistant", "secret.key")
}

func samePath(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	return errA == nil && errB == nil && filepath.Clean(aa) == filepath.Clean(bb)
}

func copyRequired(source, destination string) error {
	if err := copyFile(source, destination); err != nil {
		return fmt.Errorf("collect required file %s: %w", filepath.Base(source), err)
	}
	return os.Chmod(destination, 0o600)
}

func copyOptional(source, destination string) error {
	if _, err := os.Lstat(source); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return copyFile(source, destination)
}

func ephemeralRuntimeFile(name string) bool {
	base := filepath.Base(name)
	return base == ".lock" || strings.HasSuffix(base, ".lock") || strings.HasSuffix(base, ".pid") ||
		strings.HasSuffix(base, ".sock") || strings.HasSuffix(base, ".log") || strings.Contains(base, ".tmp-")
}

// copyTree copies the regular files under source. Sockets are skipped
// everywhere (live endpoints, not data); skipRuntime also skips lock, pid, log
// and temporary files, and is only for directories the product itself writes,
// never for the owner's files.
func copyTree(source, destination string, skipRuntime bool) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a real directory", source)
	}
	if err := os.MkdirAll(destination, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(source, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == source {
			return nil
		}
		rel, err := filepath.Rel(source, name)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("symbolic-link directory %s is not supported", name)
			}
			return os.MkdirAll(filepath.Join(destination, rel), 0o700)
		}
		if entry.Type()&os.ModeSocket != 0 || (skipRuntime && ephemeralRuntimeFile(name)) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular runtime file %s is not supported", name)
		}
		return copyFile(name, filepath.Join(destination, rel))
	})
}

func copyFile(source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", source)
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o111 != 0 {
		if err := out.Chmod(0o700); err != nil {
			out.Close()
			return err
		}
	}
	_, copyErr := io.Copy(out, in)
	if syncErr := out.Sync(); copyErr == nil {
		copyErr = syncErr
	}
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	return copyErr
}

// renameFile and removeAll are os.Rename and os.RemoveAll; tests replace them
// to make the file transaction's steps fail.
var (
	renameFile = os.Rename
	removeAll  = os.RemoveAll
)

type restoreItem struct {
	source string
	target string
}

type restoreRecord struct {
	item          restoreItem
	backup        string
	temporary     string
	previousMoved bool
	installed     bool
}

type fileTransaction struct {
	id         string
	backupRoot string
	records    []*restoreRecord
}

// applyFiles installs what the bundle has, each copy staged beside its target
// before the target is renamed aside; what the bundle has no copy of stays as it
// is. The replaced files remain in mode-0700 transaction directories after
// success.
func applyFiles(ctx context.Context, home, staging string, manifest *Manifest, id string) (previous string, rollback func() error, returnErr error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return "", nil, err
	}
	items, err := restoreItems(home, staging, manifest)
	if err != nil {
		return "", nil, err
	}
	transaction := &fileTransaction{id: id, backupRoot: filepath.Join(home, ".persona-backup-previous-"+id)}
	if err := os.MkdirAll(transaction.backupRoot, 0o700); err != nil {
		return "", nil, err
	}
	committed := false
	defer func() {
		if !committed {
			returnErr = errors.Join(returnErr, transaction.rollback())
		}
	}()
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		if err := transaction.apply(item); err != nil {
			return "", nil, err
		}
	}
	committed = true
	if emptyDirectory(transaction.backupRoot) {
		_ = os.Remove(transaction.backupRoot)
		transaction.backupRoot = ""
	}
	return transaction.backupRoot, transaction.rollback, nil
}

// leftInPlaceNotes names what the manifest records as empty (a runtime directory
// that held no files) while this install has it. Restore does not reproduce that absence: it leaves the install's copy
// where it is, untouched, and says so. Call it before the files change.
func leftInPlaceNotes(home, staging string, manifest *Manifest) ([]string, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	var notes []string
	for _, name := range manifest.RuntimeDirectories {
		staged := filepath.Join(staging, "runtime", filepath.FromSlash(name))
		if _, err := os.Lstat(staged); err == nil && !emptyDirectory(staged) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(home, filepath.FromSlash(name))); err == nil {
			notes = append(notes, fmt.Sprintf("note: the bundle records an empty %s; this install's %s was left in place, untouched", name, name))
		}
	}
	return notes, nil
}

// dockerPasswordKept reports whether restore leaves the install's own
// docker/db-password in place although the bundle carries one.
func dockerPasswordKept(home string, manifest *Manifest) bool {
	for _, entry := range manifest.Files {
		if entry.Path == "runtime/docker/db-password" {
			_, err := os.Lstat(filepath.Join(home, "docker", "db-password"))
			return err == nil
		}
	}
	return false
}

func restoreItems(home, staging string, manifest *Manifest) ([]restoreItem, error) {
	var items []restoreItem
	for _, name := range []string{"hub.json", "secret.key"} {
		items = append(items, restoreItem{source: filepath.Join(staging, "runtime", name), target: filepath.Join(home, name)})
	}
	for _, name := range optionalRootFiles {
		// A Docker install's database password stays: the role's password is
		// not part of the bundle, so the new or surviving cluster only accepts
		// the one its own file names, and a bundle's copy (from the cluster it
		// was taken on) would stop the containers from starting. Only an install
		// with none gets the bundle's.
		if name == "docker/db-password" {
			if _, err := os.Lstat(filepath.Join(home, filepath.FromSlash(name))); err == nil {
				continue
			}
		}
		items = append(items, restoreItem{source: filepath.Join(staging, "runtime", filepath.FromSlash(name)), target: filepath.Join(home, filepath.FromSlash(name))})
	}
	// A pending rotation key (secret.key.next-<fingerprint>) may be the only copy
	// of a key: one the install has is never moved, and the bundle's is installed
	// only under a name the install does not have (the name is the key's
	// fingerprint, so a file of the same name holds the same key).
	for _, entry := range manifest.Files {
		rel, ok := strings.CutPrefix(entry.Path, "runtime/")
		if !ok || strings.Contains(rel, "/") || !strings.HasPrefix(rel, "secret.key.next-") {
			continue
		}
		target := filepath.Join(home, rel)
		if _, err := os.Lstat(target); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		items = append(items, restoreItem{source: filepath.Join(staging, "runtime", rel), target: target})
	}
	for _, name := range append([]string{"managers/assistant"}, optionalRuntimeDirectories...) {
		items = append(items, restoreItem{source: filepath.Join(staging, "runtime", filepath.FromSlash(name)), target: filepath.Join(home, filepath.FromSlash(name))})
	}
	return items, nil
}

func (t *fileTransaction) apply(item restoreItem) error {
	// What the bundle has no copy of is not the bundle's to replace: it stays
	// in the live install, untouched (never moved aside with nothing in its
	// place).
	if _, err := os.Lstat(item.source); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	record := &restoreRecord{item: item}
	t.records = append(t.records, record)
	parent := filepath.Dir(item.target)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	record.temporary = filepath.Join(parent, fmt.Sprintf(".%s.persona-new-%s-%d", filepath.Base(item.target), t.id, len(t.records)))
	if err := copyRecursive(item.source, record.temporary); err != nil {
		return err
	}
	record.backup = filepath.Join(t.backupRoot, fmt.Sprintf("%03d-%s", len(t.records), filepath.Base(item.target)))
	if _, err := os.Lstat(item.target); err == nil {
		if err := os.MkdirAll(filepath.Dir(record.backup), 0o700); err != nil {
			return err
		}
		if err := renameFile(item.target, record.backup); err != nil {
			return fmt.Errorf("preserve %s before restore: %w", filepath.Base(item.target), err)
		}
		record.previousMoved = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := renameFile(record.temporary, item.target); err != nil {
		return fmt.Errorf("install staged %s: %w", filepath.Base(item.target), err)
	}
	record.installed = true
	return secretkey.SyncDir(filepath.Dir(item.target))
}

// rollback puts every original back. The previous-files directories are
// removed only once empty: an original that could not be put back stays in
// them, and the error names it, its directory, and what to do.
func (t *fileTransaction) rollback() error {
	var errs []error
	for i := len(t.records) - 1; i >= 0; i-- {
		record := t.records[i]
		if record.installed {
			if err := removeAll(record.item.target); err != nil {
				if record.previousMoved {
					errs = append(errs, fmt.Errorf("remove the restored %s so that its original can go back: %w", record.item.target, err))
				} else {
					errs = append(errs, fmt.Errorf("remove %s, which the restore installed and this install did not have: %w; remove it by hand", record.item.target, err))
				}
			} else {
				record.installed = false
			}
		}
		if record.previousMoved {
			if err := renameFile(record.backup, record.item.target); err != nil {
				errs = append(errs, fmt.Errorf("put the original %s back from %s: %w", record.item.target, record.backup, err))
			} else {
				record.previousMoved = false
			}
		}
		if record.temporary != "" {
			_ = os.RemoveAll(record.temporary)
		}
	}
	var kept []string
	for _, root := range []string{t.backupRoot} {
		if root == "" {
			continue
		}
		if err := os.Remove(root); err != nil && !errors.Is(err, os.ErrNotExist) {
			kept = append(kept, root)
		}
	}
	if len(kept) > 0 {
		errs = append(errs, fmt.Errorf("the file rollback is incomplete; the originals it could not put back are preserved in %s, each as NNN-<name> (NNN is the order restore replaced them in). "+
			"Move each back to its place by hand (removing what the restore installed there first), then delete the emptied directory", strings.Join(kept, " and ")))
	}
	return errors.Join(errs...)
}

func copyRecursive(source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		return copyFile(source, destination)
	}
	if !info.IsDir() {
		return errors.New("staged restore input is not a regular file or directory")
	}
	return copyTree(source, destination, false)
}

func emptyDirectory(name string) bool {
	entries, err := os.ReadDir(name)
	return err == nil && len(entries) == 0
}
