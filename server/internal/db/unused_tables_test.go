package db

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

// keptUnused are tables that no code names and that stay all the same: the owner's ask of 2026-12-28
// (odc_ab153d13e670), who was offered to drop them with 42 others and said no. They are no leftovers to clean up.
var keptUnused = map[string]string{
	"subscriptions":             "the owner keeps it",
	"legacy_schema_migrations":  "the owner keeps it: the migrations PostgreSQL had applied before SQLite took over",
	"deleted_request_gates":     "kept for rollback compatibility after its last reader was removed, until owner approval to drop",
	"a2a_spawn_turns":           "kept for rollback compatibility after its last reader was removed, until owner approval to drop",
	"task_workspace_heads":      "empty backend task-workspace table kept for rollback compatibility until owner approval to drop",
	"task_workspace_operations": "empty backend task-workspace table kept for rollback compatibility until owner approval to drop",
	"todo_workspace_rules":      "empty backend task-workspace table kept for rollback compatibility until owner approval to drop",
	"workspace_naming_plans":    "empty backend task-workspace table kept for rollback compatibility until owner approval to drop",
}

// A table whose last reader is removed is removed too: each one the migrations leave is named by code, or the owner
// keeps it.
func TestEveryTableIsNamedByCode(t *testing.T) {
	named, seen := tablesNamedByCode(t), map[string]bool{}
	for _, sets := range []Sets{HubSet, ManagerSet} {
		d, err := Open(t.Context(), dbtest.Path(t), sets)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		_, rows := schemaAndRows(t, d)
		for _, table := range slices.Sorted(maps.Keys(rows)) {
			seen[table] = true
			if !named[table] && keptUnused[table] == "" {
				t.Errorf("no code names the table %s. Drop it, one release after its last reader went (a rollback starts the "+
					"build before on this schema) and with the owner's word for its data; see AGENTS/04-database.md", table)
			}
		}
	}
	for table, why := range keptUnused {
		if !seen[table] {
			t.Errorf("the table %s is gone, but %s", table, why)
		}
	}
}

var afterTableKeyword = regexp.MustCompile(`\b(?:FROM|JOIN|INTO|UPDATE|TABLE)\s+(\w+)`)

// tablesNamedByCode are the words where SQL names a table in the strings of the server's code, tests aside. A statement
// put together from parts has its table in a string of its own: that counts in this package only, for elsewhere the same
// word can mean anything.
func tablesNamedByCode(t *testing.T) map[string]bool {
	t.Helper()
	named := map[string]bool{}
	err := filepath.WalkDir(filepath.Join("..", ".."), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var tokens scanner.Scanner
		tokens.Init(token.NewFileSet().AddFile(path, -1, len(source)), source, nil, 0)
		for {
			_, kind, literal := tokens.Scan()
			if kind == token.EOF {
				return nil
			}
			if kind != token.STRING {
				continue
			}
			text, err := strconv.Unquote(literal)
			if err != nil {
				return err
			}
			dir := filepath.Base(filepath.Dir(path))
			if dir == "db" || dir == "hubstore" || dir == "managerstore" {
				named[text] = true
			}
			for _, match := range afterTableKeyword.FindAllStringSubmatch(text, -1) {
				named[match[1]] = true
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return named
}
