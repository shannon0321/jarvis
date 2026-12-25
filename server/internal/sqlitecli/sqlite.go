package sqlitecli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Program finds the user's SQLite CLI without searching the working directory.
func Program() (string, error) { return findProgram(fallbackDirs) }

func findProgram(fallback func() []string) (string, error) {
	if path, err := exec.LookPath("sqlite3"); err == nil {
		return path, nil
	}
	for _, dir := range fallback() {
		dir = strings.TrimSpace(dir)
		if !filepath.IsAbs(dir) {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(dir, "sqlite3")); err == nil {
			return path, nil
		}
	}
	return "", &exec.Error{Name: "sqlite3", Err: exec.ErrNotFound}
}

// Target is what sqlite3 -readonly is given to open the App's database at db. The App keeps its databases in WAL
// mode and removes their -wal and -shm when it closes one (it quit, or the database was idle); a read-only connection
// cannot open a WAL database whose -shm is gone ("unable to open database file", seen with macOS's sqlite3 3.51), so such
// a database is opened as immutable — without locks or a -shm — and read as it was last checkpointed: with the App's
// connection closed, the file holds every change it committed. The path otherwise (the App has it open, or it is not in
// WAL mode).
func Target(db string) string {
	if _, err := os.Stat(db + "-shm"); err == nil {
		return db
	}
	f, err := os.Open(db)
	if err != nil {
		return db
	}
	defer f.Close()
	var header [20]byte // bytes 18 and 19, the file format's write and read versions, are 2 in WAL mode
	if _, err := io.ReadFull(f, header[:]); err != nil || header[18] != 2 || header[19] != 2 {
		return db
	}
	p := filepath.ToSlash(db)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // C:/… on Windows: file:///C:/…
	}
	return (&url.URL{Scheme: "file", Path: p, RawQuery: "immutable=1"}).String()
}

// JSON runs a read-only query within the usual SQLite CLI budget.
func JSON(ctx context.Context, db, query string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return jsonUntil(ctx, db, query)
}

func jsonUntil(ctx context.Context, db, query string) ([]byte, error) {
	sqlite, err := Program()
	if err != nil {
		return nil, err
	}
	return JSONFrom(ctx, sqlite, Target(db), query)
}

// JSONFrom uses a caller-pinned executable and database target across related reads.
func JSONFrom(ctx context.Context, sqlite, target, query string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, sqlite, "-readonly", "-bail", "-json", "-cmd", ".timeout 2000", target, query)
	hideWindow(cmd)
	return cmd.Output()
}

func Query(ctx context.Context, db, query string, rows any) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return QueryUntil(ctx, db, query, rows)
}

func QueryUntil(ctx context.Context, db, query string, rows any) error {
	out, err := jsonUntil(ctx, db, query)
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return err
	}
	return json.Unmarshal(out, rows)
}
