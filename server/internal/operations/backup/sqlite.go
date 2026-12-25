package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

type sqliteBackend struct{}

func DatabaseSet(part string) (db.Sets, error) {
	switch part {
	case "hub":
		return db.HubSet, nil
	case "manager":
		return db.ManagerSet, nil
	}
	return 0, errors.New("SQLite database part must be hub or manager")
}

func (sqliteBackend) Identity(ctx context.Context, target Target, part, name string) (DatabaseIdentity, error) {
	sets, err := DatabaseSet(part)
	if err != nil {
		return DatabaseIdentity{}, err
	}
	store, err := db.AttachReadOnly(ctx, filepath.Join(target.URL, name), sets)
	if err != nil {
		return DatabaseIdentity{}, fmt.Errorf("%s database: %w", part, err)
	}
	defer store.Close()
	if err := store.CheckIntegrity(ctx); err != nil {
		return DatabaseIdentity{}, err
	}
	version, schema, err := store.SnapshotSchema(ctx)
	if err != nil {
		return DatabaseIdentity{}, err
	}
	if len(schema) == 0 {
		return DatabaseIdentity{}, fmt.Errorf("%s database has no applied migrations", part)
	}
	for _, item := range schema {
		if item.Part != part {
			return DatabaseIdentity{}, fmt.Errorf("%s database contains another part's migration", part)
		}
	}
	out := DatabaseIdentity{ServerVersion: version, Schema: schema}
	if part == "manager" {
		record, err := store.SealingKey(ctx)
		if err != nil {
			return DatabaseIdentity{}, err
		}
		if record != nil {
			out.SealingKey = record.Fingerprint
		} else if out.SealedValues, err = store.SealedValues(ctx); err != nil {
			return DatabaseIdentity{}, err
		}
	}
	return out, nil
}

func (sqliteBackend) Quiesced(_ context.Context, target Target, name string, _ bool) error {
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(filepath.Join(target.URL, name+suffix)); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return fmt.Errorf("SQLite %s sidecar remains; stop all database users and checkpoint before restoring", target.Part)
		}
	}
	return nil
}

func (sqliteBackend) Dump(ctx context.Context, target Target, destination string) error {
	return createSQLiteSnapshot(ctx, filepath.Join(target.URL, target.Database), destination, target.Part)
}

// createSQLiteSnapshot reads a consistent snapshot without taking the runtime
// writer lock, validates the snapshot, and atomically publishes the compressed file.
func createSQLiteSnapshot(ctx context.Context, source, output, part string) error {
	sets, err := DatabaseSet(part)
	if err != nil {
		return err
	}
	store, err := db.AttachReadOnly(ctx, source, sets)
	if err != nil {
		return err
	}
	defer store.Close()
	dir := filepath.Dir(output)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".sqlite-vacuum-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	snapshot := filepath.Join(stage, "snapshot.sqlite")
	if err := store.VacuumInto(ctx, snapshot); err != nil {
		return err
	}
	if err := os.Chmod(snapshot, 0o600); err != nil {
		return err
	}
	// VACUUM INTO starts the new file in rollback-journal mode. Initialize
	// its WAL header before the read-only verifier opens it.
	copyStore, err := db.Attach(ctx, snapshot, sets)
	if err != nil {
		return err
	}
	copyStore.Close()
	backend := sqliteBackend{}
	if _, err := backend.Identity(ctx, Target{URL: stage}, part, filepath.Base(snapshot)); err != nil {
		return err
	}
	raw, err := os.Open(snapshot)
	if err != nil {
		return err
	}
	defer raw.Close()
	tmp, err := os.CreateTemp(dir, ".sqlite-zstd-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	writer, err := zstd.NewWriter(tmp, zstd.WithEncoderConcurrency(1))
	if err != nil {
		tmp.Close()
		return err
	}
	_, err = io.Copy(writer, contextReader{ctx, raw})
	if err = errors.Join(err, writer.Close(), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), output); err != nil {
		return err
	}
	return secretkey.SyncDir(dir)
}

func (sqliteBackend) Create(_ context.Context, target Target, name string) error {
	if err := os.MkdirAll(target.URL, 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(target.URL, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return file.Close()
}

func (sqliteBackend) Restore(ctx context.Context, target Target, name, dump string) error {
	source, err := os.Open(dump)
	if err != nil {
		return err
	}
	defer source.Close()
	reader, err := zstd.NewReader(source, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
	if err != nil {
		return err
	}
	defer reader.Close()
	dst, err := os.OpenFile(filepath.Join(target.URL, name), os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dst, contextReader{ctx, reader})
	return errors.Join(copyErr, dst.Sync(), dst.Close())
}

func (sqliteBackend) Drop(_ context.Context, target Target, name string) error {
	err := os.Remove(filepath.Join(target.URL, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (sqliteBackend) Rename(ctx context.Context, target Target, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(target.URL, to)); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("database destination %q already exists", to)
		}
		return err
	}
	if err := os.Rename(filepath.Join(target.URL, from), filepath.Join(target.URL, to)); err != nil {
		return err
	}
	return secretkey.SyncDir(target.URL)
}

func (sqliteBackend) Exists(_ context.Context, target Target, name string) (bool, error) {
	info, err := os.Lstat(filepath.Join(target.URL, name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("database %q is not a regular file", name)
	}
	return true, nil
}

func sortedIdentities(identity DatabaseIdentity) DatabaseIdentity {
	identity.Schema = append([]Migration(nil), identity.Schema...)
	sort.Slice(identity.Schema, func(i, j int) bool {
		if identity.Schema[i].Version != identity.Schema[j].Version {
			return identity.Schema[i].Version < identity.Schema[j].Version
		}
		if identity.Schema[i].Name != identity.Schema[j].Name {
			return identity.Schema[i].Name < identity.Schema[j].Name
		}
		return identity.Schema[i].Part < identity.Schema[j].Part
	})
	return identity
}

func cleanupContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}
