// Package dbtest reserves private SQLite paths for server tests.
package dbtest

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Env carries a test database path to tests that relaunch their own binary.
const Env = "PERSONA_TEST_DATABASE_URL"

// TemplateEnv, set to 1 in a test process, makes db.Open start each new file as a byte copy of its
// migration set, migrated once per process and checked against the embedded migrations on every open.
const TemplateEnv = "PERSONA_DBTEST_TEMPLATE"

const childEnv = "PERSONA_DBTEST_CHILD"

var useTemplates = sync.OnceValue(func() error { return os.Setenv(TemplateEnv, "1") })

// Path returns a fresh SQLite file path owned by the test. Opening the file
// with db.Open gives it the migration set for the store under test, copied
// from the process's migrated template.
func Path(t testing.TB) string {
	t.Helper()
	if err := useTemplates(); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(t.TempDir(), "test.sqlite")
}

// Main creates a private database path for a test binary and its subprocesses.
func Main(m *testing.M) int {
	if err := useTemplates(); err != nil {
		fmt.Fprintf(os.Stderr, "dbtest: %v\n", err)
		return 1
	}
	if os.Getenv(childEnv) == "1" {
		return m.Run()
	}
	dir, err := os.MkdirTemp("", "persona-dbtest-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "dbtest: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)

	if err := os.Setenv(Env, filepath.Join(dir, "test.sqlite")); err != nil {
		fmt.Fprintf(os.Stderr, "dbtest: %v\n", err)
		return 1
	}
	if err := os.Setenv(childEnv, "1"); err != nil {
		fmt.Fprintf(os.Stderr, "dbtest: %v\n", err)
		return 1
	}
	return m.Run()
}
