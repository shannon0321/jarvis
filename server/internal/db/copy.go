package db

import (
	"context"
	"io/fs"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// HubTables lists tables declared by the Hub migration set.
func HubTables() []string { return tablesOfSet("hub") }

// ManagerTables lists tables declared by the Manager migration set.
func ManagerTables() []string { return tablesOfSet("manager") }

var createTable = lazyre.New(`(?im)^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?"?([a-z_][a-z0-9_]*)`)

func tablesOfSet(set string) []string {
	files, _ := fs.Glob(migrations, "migrations/"+set+"/*.sql")
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		body, _ := fs.ReadFile(migrations, f)
		for _, match := range createTable.FindAllStringSubmatch(string(body), -1) {
			if name := strings.ToLower(match[1]); !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out
}

// Tables lists the application's ordinary tables without SQLite or migration metadata.
func (d *DB) Tables(ctx context.Context) ([]string, error) {
	rows, err := d.Query(ctx, `SELECT name FROM pragma_table_list
		WHERE schema='main' AND type='table' AND name NOT LIKE 'sqlite_%'
		AND name NOT IN ('schema_migrations', 'legacy_schema_migrations') ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return CollectRows(rows, RowTo[string])
}
