package assistant

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/dbpath"
)

// manager.json is written 0600 in a 0700 directory and read back; what it must have is checked both ways.
func TestManagerConfigReadWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "managers", "m-abc123")
	c := ManagerConfig{ID: "m-abc123", Name: "工作", Hub: "http://[fd00::20]:18660", HubID: "h1", Token: "jb_x"}
	if err := WriteManagerConfig(dir, c); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, ManagerFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", st.Mode(), err)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", st.Mode())
	}
	got, err := ReadManagerConfig(dir)
	if err != nil || *got != c {
		t.Fatalf("read %+v %v", got, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("left behind: %v", entries)
	}
	for _, bad := range []ManagerConfig{
		{ID: "assistant", Hub: c.Hub, Token: "t"}, // the hub's own
		{ID: "M-1", Hub: c.Hub, Token: "t"},
		{ID: "m-1", Hub: "[fd00::20]:18660", Token: "t"},
		{ID: "m-1", Hub: c.Hub},
	} {
		if err := WriteManagerConfig(t.TempDir(), bad); err == nil {
			t.Errorf("wrote %+v", bad)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ManagerFile), []byte(`{"id":"m-1","hub":"http://x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadManagerConfig(dir); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("no token read as %v", err)
	}
}

// A legacy runtime cannot open an absent new file and lose sight of its state.
func TestManagerConfigRequiresMigratedDatabase(t *testing.T) {
	dir := t.TempDir()
	c := &ManagerConfig{}
	path, err := c.LocalDatabasePath(dir)
	if err != nil || path != filepath.Join(dir, "db", "manager.sqlite") {
		t.Fatalf("default database: %q %v", path, err)
	}
	c.DatabaseURL = "postgres://legacy@example.com/manager"
	if _, err := c.LocalDatabasePath(dir); !errors.Is(err, dbpath.ErrMigrationRequired) {
		t.Fatalf("unmigrated database: %v", err)
	}
}

// The manager says its own id in manager.hello; the assistant the hub starts says assistant, as before.
func TestBusHelloSaysTheManagersID(t *testing.T) {
	for id, want := range map[string]string{"": AssistantID, "m-0a1b2c": "m-0a1b2c"} {
		b := NewBusHub(BusOptions{ID: id, Hub: "http://[fd00::20]:18660", Token: "t"})
		p, _ := b.client.HelloParams().(map[string]any)
		if p["id"] != want {
			t.Errorf("id %q says %v", id, p["id"])
		}
		if b.client.StopWhenRevoked {
			t.Errorf("StopWhenRevoked without asking")
		}
	}
}
