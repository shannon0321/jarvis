package db

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extension"
)

type planTestStore struct {
	*DB
	commits int
}

func (s *planTestStore) PutExtensionPlan(ctx context.Context, rows []extension.Record) error {
	s.commits++
	return s.DB.PutExtensionPlan(ctx, rows)
}

type planTestSealer struct{}

func (planTestSealer) Seal(s string) (string, error) { return "synthetic:" + s, nil }
func (planTestSealer) Open(s string) (string, error) { return strings.TrimPrefix(s, "synthetic:"), nil }

func planTestPackage(t *testing.T, id, version string, pack bool) string {
	t.Helper()
	m := map[string]any{"manifest_version": 1, "id": id, "name": id, "version": version}
	if pack {
		m["extension_pack"] = []map[string]string{{"id": "a-existing", "version": ">=2.0.0"}, {"id": "b-new"}}
	} else {
		m["contributes"] = map[string]any{"providers": []map[string]string{{"id": id + "-provider", "name": id, "base_url": "https://provider.example.com"}}}
		m["configuration"] = map[string]any{"type": "object", "properties": map[string]any{"saved": map[string]string{"type": "string"}}}
		m["secrets"] = []map[string]any{{"name": "api_key", "title": "Example key", "required": true}}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, extension.ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "README.md"), []byte(id+" "+version), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestExtensionPlanSQLiteFailureRestoresPackagesAndRecords(t *testing.T) {
	for _, failure := range []string{"prevalidation", "second", "main", "commit"} {
		t.Run(failure, func(t *testing.T) {
			d, ctx := open(t), t.Context()
			cleanupRows := func() {
				t.Helper()
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := d.pool.Exec(cleanupCtx, `DELETE FROM plugin_audit WHERE plugin IN ('a-existing','b-new','z-pack'); DELETE FROM plugins WHERE id IN ('a-existing','b-new','z-pack')`); err != nil {
					t.Error(err)
				}
			}
			cleanupRows()
			t.Cleanup(cleanupRows)
			root := t.TempDir()
			store := &planTestStore{DB: d}
			reg := extension.NewRegistry(root, store, planTestSealer{}, 202611100000)
			preview := func(id, version, upgrade string, pack bool) *extension.Preview {
				t.Helper()
				pv, err := reg.Preview(ctx, planTestPackage(t, id, version, pack), upgrade)
				if err != nil {
					t.Fatal(err)
				}
				return pv
			}
			first := preview("a-existing", "0.9.0", "", false)
			if _, err := reg.Install(ctx, first.ID, first.Digest, "test"); err != nil {
				t.Fatal(err)
			}
			first = preview("a-existing", "1.0.0", "a-existing", false)
			if _, err := reg.Upgrade(ctx, "a-existing", first.ID, first.Digest, "test"); err != nil {
				t.Fatal(err)
			}
			if err := reg.SetConfig(ctx, "a-existing", json.RawMessage(`{"saved":"retained"}`), "test"); err != nil {
				t.Fatal(err)
			}
			if err := reg.SetSecret(ctx, "a-existing", "api_key", "synthetic-value", "test"); err != nil {
				t.Fatal(err)
			}
			if err := reg.SetContribution(ctx, "a-existing", "providers", "a-existing-provider", false, "test"); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(reg.DataDir("a-existing"), 0o700); err != nil {
				t.Fatal(err)
			}
			data := filepath.Join(reg.DataDir("a-existing"), "retained.txt")
			if err := os.WriteFile(data, []byte("synthetic user data"), 0o600); err != nil {
				t.Fatal(err)
			}
			beforeReg := reg.Snapshot("a-existing").Record
			beforeRows, err := d.Extensions(ctx)
			if err != nil {
				t.Fatal(err)
			}
			beforeSecrets, err := d.ExtensionSecrets(ctx, "a-existing")
			if err != nil {
				t.Fatal(err)
			}
			var beforeSecretTime time.Time
			if err = d.pool.QueryRow(ctx, `SELECT updated_at FROM plugin_secrets WHERE plugin='a-existing' AND name='api_key'`).Scan(&beforeSecretTime); err != nil {
				t.Fatal(err)
			}
			var beforeAudit int
			if err = d.pool.QueryRow(ctx, `SELECT count(*) FROM plugin_audit`).Scan(&beforeAudit); err != nil {
				t.Fatal(err)
			}
			first = preview("a-existing", "2.0.0", "a-existing", false)
			second := preview("b-new", "1.0.0", "", false)
			main := preview("z-pack", "1.0.0", "", true)
			main.Bundle = []*extension.Preview{first, second}
			refs := []extension.PreviewRef{{PreviewID: first.ID, Digest: first.Digest}, {PreviewID: second.ID, Digest: second.Digest}}
			id := "b-new"
			if failure != "second" {
				id = "z-pack"
			}
			var fault string
			switch failure {
			case "prevalidation":
				main.Unresolved = []string{"shared >=2.0.0"}
			case "commit":
				fault = fmt.Sprintf(`CREATE TABLE plan_parent (id TEXT PRIMARY KEY);
					CREATE TABLE plan_child(id TEXT REFERENCES plan_parent(id) DEFERRABLE INITIALLY DEFERRED);
					CREATE TRIGGER extension_plan_fail AFTER INSERT ON plugins
					WHEN new.id = '%s' BEGIN INSERT INTO plan_child VALUES (new.id); END;`, id)
			default:
				fault = fmt.Sprintf(`CREATE TRIGGER extension_plan_fail BEFORE INSERT ON plugins
					WHEN new.id = '%s' BEGIN SELECT RAISE(ABORT, 'synthetic plan failure'); END;`, id)
			}
			if fault != "" {
				if _, err := d.Exec(ctx, fault); err != nil {
					t.Fatal(err)
				}
			}

			calls := 0
			beforeCommits := store.commits
			reg.OnChange = func(extension.Change) { calls++ }
			if _, err = reg.InstallPlan(ctx, main.ID, main.Digest, refs, "test"); err == nil {
				t.Fatal("injected plan failure was accepted")
			}
			if failure == "prevalidation" && store.commits != beforeCommits {
				t.Fatal("prevalidation reached the SQLite transaction")
			}
			if !reflect.DeepEqual(beforeReg, reg.Snapshot("a-existing").Record) {
				t.Error("registry record changed")
			}
			rows, e := d.Extensions(ctx)
			if e != nil || !reflect.DeepEqual(beforeRows, rows) {
				t.Error("database records changed:", e)
			}
			secrets, e := d.ExtensionSecrets(ctx, "a-existing")
			if e != nil || !reflect.DeepEqual(beforeSecrets, secrets) {
				t.Error("sealed secrets changed:", e)
			}
			var secretTime time.Time
			if e = d.pool.QueryRow(ctx, `SELECT updated_at FROM plugin_secrets WHERE plugin='a-existing' AND name='api_key'`).Scan(&secretTime); e != nil || !secretTime.Equal(beforeSecretTime) {
				t.Error("secret was rewritten:", e)
			}
			var audit int
			if e = d.pool.QueryRow(ctx, `SELECT count(*) FROM plugin_audit`).Scan(&audit); e != nil || audit != beforeAudit || calls != 0 {
				t.Error("failure published, audited or activated:", e)
			}
			for _, version := range []string{"0.9.0", "1.0.0"} {
				b, e := os.ReadFile(filepath.Join(root, "installed", "a-existing", version, "README.md"))
				if e != nil || string(b) != "a-existing "+version {
					t.Error("old package changed:", version, e)
				}
			}
			for _, entry := range []struct{ id, version string }{{"a-existing", "2.0.0"}, {"b-new", "1.0.0"}, {"z-pack", "1.0.0"}} {
				if _, e = os.Stat(filepath.Join(root, "installed", entry.id, entry.version)); !os.IsNotExist(e) {
					t.Error("partial package remained:", entry, e)
				}
			}
			if b, e := os.ReadFile(data); e != nil || !bytes.Equal(b, []byte("synthetic user data")) {
				t.Error("user data changed:", e)
			}
			for _, pv := range []*extension.Preview{first, second, main} {
				if reg.PreviewOf(pv.ID) == nil {
					t.Error("failed preview consumed:", pv.Manifest.ID)
				}
			}
			if _, err := d.Exec(ctx, `DROP TRIGGER IF EXISTS extension_plan_fail`); err != nil {
				t.Fatal(err)
			}
			main.Unresolved = nil
			if _, err = reg.InstallPlan(ctx, main.ID, main.Digest, refs, "test"); err != nil {
				t.Fatal("retry failed:", err)
			}
			if reg.Snapshot("a-existing").Record.Version != "2.0.0" || calls != 3 {
				t.Fatal("retry did not publish complete plan")
			}
			secrets, e = d.ExtensionSecrets(ctx, "a-existing")
			if e != nil || !reflect.DeepEqual(beforeSecrets, secrets) {
				t.Error("successful retry changed sealed secrets:", e)
			}
		})
	}
}
