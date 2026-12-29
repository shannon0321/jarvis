package db

import (
	"context"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// Each set's migration takes away the tables and triggers it names, with their indexes, and changes nothing else: not
// the schema of what stays, not its rows. A write that used to fire a dropped trigger still works.
func TestDroppingTheUnusedTablesLeavesTheRestAlone(t *testing.T) {
	const at = "'2026-01-01T00:00:00.000000000Z'"
	for _, c := range []struct {
		part             string
		sets             Sets
		tables, triggers int
		rows             string // in tables that stay, and in ones that go and refer to each other
		write            func(context.Context, *DB) error
	}{
		{"hub", HubSet, 12, 4, `
			INSERT INTO legacy_schema_migrations (version, name, applied_at) VALUES (1, 'first', ` + at + `);
			INSERT INTO bus_identities (id, role, token_hash) VALUES ('m-1', 'manager', 'hash');
			INSERT INTO owner_subjects (issuer, subject, label) VALUES ('issuer', 'subject', 'Me');
			INSERT INTO owner_bindings (credential_id, issuer, subject) VALUES ('phone', 'issuer', 'subject')`,
			func(ctx context.Context, d *DB) error {
				if _, err := d.Exec(ctx, `INSERT INTO device_tokens (id, name, kind, role, token_hash) VALUES ('phone', 'Phone', 'device', 'full', 'hash')`); err != nil {
					return err
				}
				if _, err := d.Exec(ctx, `UPDATE device_tokens SET revoked_at = persona_now() WHERE id = 'phone'`); err != nil {
					return err
				}
				_, err := d.Exec(ctx, `DELETE FROM bus_identities WHERE id = 'm-1'`)
				return err
			}},
		{"manager", ManagerSet, 30, 2, `
			INSERT INTO legacy_schema_migrations (version, name, applied_at) VALUES (1, 'first', ` + at + `);
			INSERT INTO subscriptions (id, connector, source, revision, data, created_at, updated_at)
				VALUES ('kept', 'connector', 'source', 1, '{}', ` + at + `, ` + at + `);
			INSERT INTO subscription_seen (subscription_id, uid, content_hash, first_seen_at) VALUES ('kept', 'uid', 'hash', ` + at + `);
			INSERT INTO agent_shares (id, issuer, subject, machine, session_id, token_hash, expires_at, live, body)
				VALUES ('share', 'issuer', 'subject', 'box', 's', printf('%064d', 1), ` + at + `, 0, '{}');
			INSERT INTO agent_share_creations (actor, request_id, digest, share_id) VALUES ('me', 'request', 'digest', 'share');
			INSERT INTO workspace_board (data) VALUES ('{}');
			INSERT INTO workspace_board_activity (revision, change_count, card_count, kinds, card_ids, changes, encoded_bytes)
				VALUES (1, 0, 0, '[]', '[]', '[]', 0)`,
			func(ctx context.Context, d *DB) error {
				if _, err := d.Exec(ctx, `INSERT INTO node_sessions (machine_id, session_id, creation_id, incarnation, started_at) VALUES ('box', 's', 'creation', 'incarnation', `+at+`)`); err != nil {
					return err
				}
				_, err := d.Exec(ctx, `UPDATE node_sessions SET incarnation = 'incarnation' WHERE machine_id = 'box' AND session_id = 's'`)
				return err
			}},
	} {
		t.Run(c.part, func(t *testing.T) {
			ctx := t.Context()
			older, drop := migrationsBefore(t, c.part, "_drop_unused_tables.sql")
			d, err := openFile(ctx, filepath.Join(t.TempDir(), c.part+".sqlite"), c.sets, "rwc")
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if err := d.migrateFrom(ctx, older); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Exec(ctx, c.rows); err != nil {
				t.Fatal(err)
			}
			schema, rows := schemaAndRows(t, d)

			gone := map[string][]string{}
			for _, m := range regexp.MustCompile(`(?m)^DROP (TABLE|TRIGGER) IF EXISTS (\w+);$`).FindAllStringSubmatch(drop, -1) {
				if _, ok := schema[m[2]]; !ok {
					t.Errorf("the migration drops %s, which the set never made", m[2])
				}
				gone[m[1]] = append(gone[m[1]], m[2])
			}
			if len(gone["TABLE"]) != c.tables || len(gone["TRIGGER"]) != c.triggers {
				t.Fatalf("the migration names %d tables and %d triggers; %d and %d are approved",
					len(gone["TABLE"]), len(gone["TRIGGER"]), c.tables, c.triggers)
			}
			if _, err := d.Exec(ctx, drop); err != nil {
				t.Fatal(err)
			}
			maps.DeleteFunc(schema, func(name string, object [2]string) bool {
				return slices.Contains(gone["TABLE"], object[0]) || slices.Contains(gone["TRIGGER"], name)
			})
			maps.DeleteFunc(rows, func(table string, _ int) bool { return slices.Contains(gone["TABLE"], table) })
			leftSchema, leftRows := schemaAndRows(t, d)
			if !maps.Equal(leftSchema, schema) {
				t.Errorf("the schema that is left: %v\nwant the old one without what the migration names: %v", leftSchema, schema)
			}
			if !maps.Equal(leftRows, rows) {
				t.Errorf("the rows that are left: %v\nwant: %v", leftRows, rows)
			}
			if err := c.write(ctx, d); err != nil {
				t.Errorf("a write that used to fire a dropped trigger: %v", err)
			}
		})
	}
}

// The settings migration deletes the keys it names and no other, whatever they hold.
func TestDeletingTheOldSettingsLeavesTheRestAlone(t *testing.T) {
	ctx := t.Context()
	older, body := migrationsBefore(t, "manager", "_delete_old_settings.sql")
	d, err := openFile(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), ManagerSet, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.migrateFrom(ctx, older); err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile(`(?m)^    '(\S+)',?$`).FindAllStringSubmatch(body, -1)
	if len(named) != 18 {
		t.Fatalf("the migration names %d settings; 5 copies and 13 unused ones are approved", len(named))
	}
	stays := []string{"assistant", "assistant.owner", "botmux/box", "bots.feishu", "sessions.archived.other"}
	for _, m := range named {
		if err := d.PutSetting(ctx, m[1], map[string]string{"kept": "nothing"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range stays {
		if err := d.PutSetting(ctx, key, "stays"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(ctx, body); err != nil {
		t.Fatal(err)
	}
	left, err := d.SettingsPrefix(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(left)); !slices.Equal(got, stays) {
		t.Fatalf("settings left: %v, want %v", got, stays)
	}
}

// migrationsBefore are part's migrations older than the one whose name ends in suffix, and that one's statements.
func migrationsBefore(t *testing.T, part, suffix string) (fstest.MapFS, string) {
	t.Helper()
	names, err := fs.Glob(migrations, "migrations/"+part+"/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	older := fstest.MapFS{}
	for _, name := range names {
		body, err := migrations.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, suffix) {
			return older, string(body)
		}
		older[name] = &fstest.MapFile{Data: body}
	}
	t.Fatalf("no %s migration ends in %s", part, suffix)
	return nil, ""
}

// schemaAndRows are the table and the statement of every schema object by its name, and every table's row count.
func schemaAndRows(t *testing.T, d *DB) (map[string][2]string, map[string]int) {
	t.Helper()
	rows, err := d.Query(t.Context(), `SELECT name, tbl_name, coalesce(sql, '') FROM sqlite_schema`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	schema, counts := map[string][2]string{}, map[string]int{}
	for rows.Next() {
		var name string
		var object [2]string
		if err := rows.Scan(&name, &object[0], &object[1]); err != nil {
			t.Fatal(err)
		}
		schema[name] = object
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for name, object := range schema {
		if name != object[0] || strings.HasPrefix(name, "sqlite_") {
			continue // an index, a trigger or SQLite's own
		}
		var n int
		if err := d.QueryRow(t.Context(), `SELECT count(*) FROM "`+name+`"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[name] = n
	}
	return schema, counts
}
