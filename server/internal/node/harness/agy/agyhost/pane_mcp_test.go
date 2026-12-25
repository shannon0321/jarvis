package agyhost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPaneGatewayRegistersAndPreservesOtherServers(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := mcpConfig(home)
	program := filepath.Join(home, "bin", "persona-node")
	nodeHome := filepath.Join(home, "node")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	old := []byte(`{"extra":true,"mcpServers":{"other":{"command":"user-tool"},"persona":{"command":"personad","args":["mcp"]},"persona_a2a":{"command":"personad","args":["mcp"]}}}`)
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if current, err := PaneMCP(home, nodeHome, program, false); current || err != nil {
		t.Fatalf("legacy registration is current=%t, error=%v", current, err)
	}
	if current, err := PaneMCP(home, nodeHome, program, true); !current || err != nil {
		t.Fatalf("registration is current=%t, error=%v", current, err)
	}
	var got struct {
		Extra   bool                 `json:"extra"`
		Servers map[string]mcpServer `json:"mcpServers"`
	}
	if err := readJSON(path, &got); err != nil {
		t.Fatal(err)
	}
	persona := got.Servers["persona"]
	if !got.Extra || len(got.Servers) != 2 || got.Servers["other"].Command != "user-tool" || persona.Command != program ||
		len(persona.Args) != 1 || persona.Args[0] != "node-agy-mcp" || persona.Env["PERSONA_HOME"] != nodeHome {
		t.Fatalf("unexpected registration: %+v", got)
	}
	if current, err := PaneMCP(home, nodeHome, program, false); !current || err != nil {
		t.Fatalf("doctor no longer sees the registration: %t, %v", current, err)
	}
}

func TestManagedCacheResetKeepsOtherServersAndSharedCache(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	host := filepath.Join(root, "host")
	cache := filepath.Join(nativeData(filepath.Join(host, "home")), "mcp")
	shared := filepath.Join(root, "shared", "persona_a2a")
	for _, path := range []string{shared, filepath.Join(cache, "persona"), filepath.Join(cache, "persona_a2a"), filepath.Join(cache, "other")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := resetPersonaMCP("darwin", host); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"persona", "persona_a2a"} {
		if _, err := os.Stat(filepath.Join(cache, name)); !os.IsNotExist(err) {
			t.Fatalf("old schema cache %q remains: %v", name, err)
		}
	}
	for _, path := range []string{shared, filepath.Join(cache, "other")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("unrelated cache was affected: %v", err)
		}
	}
}

func TestPaneGatewayLeavesForeignPersonaServerAlone(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := mcpConfig(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"mcpServers":{"persona":{"url":"https://example.com/mcp"}}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PaneMCP(home, home, "persona-node", true); err == nil {
		t.Fatal("replaced a foreign server")
	}
	if raw, err := os.ReadFile(path); err != nil || !json.Valid(raw) || string(raw) != old {
		t.Fatalf("foreign server changed: %s, %v", raw, err)
	}
}

func TestPaneGatewayRepairsAnUninitializedConfiguration(t *testing.T) {
	t.Parallel()
	for name, original := range map[string]string{
		"empty":           "",
		"whitespace":      " \t\r\n ",
		"null server map": `{"mcpServers":null,"extra":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := mcpConfig(home)
			program := filepath.Join(home, "bin", "persona-node")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			if current, err := PaneMCP(home, home, program, false); current || err != nil {
				t.Fatalf("expected a repairable missing registration, got current=%t, %v", current, err)
			}
			if raw, err := os.ReadFile(path); err != nil || string(raw) != original {
				t.Fatalf("read-only check changed the configuration: %q, %v", raw, err)
			}
			if current, err := PaneMCP(home, home, program, true); !current || err != nil {
				t.Fatalf("registration is current=%t, error=%v", current, err)
			}
			if current, err := PaneMCP(home, home, program, false); !current || err != nil {
				t.Fatalf("doctor did not see the repaired registration: %t, %v", current, err)
			}
			if name == "null server map" {
				var repaired struct{ Extra bool }
				if err := readJSON(path, &repaired); err != nil || !repaired.Extra {
					t.Fatalf("repair lost the owner's setting: %+v, %v", repaired, err)
				}
			}
		})
	}
}

func TestPaneGatewayPreservesDamagedConfiguration(t *testing.T) {
	t.Parallel()
	for name, original := range map[string]string{
		"truncated object":   `{"mcpServers":{`,
		"invalid server map": `{"mcpServers":[]}`,
		"null document":      "null",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := mcpConfig(home)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, fix := range []bool{false, true} {
				if _, err := PaneMCP(home, home, "persona-node", fix); err == nil {
					t.Fatalf("doctor accepted an invalid configuration with fix=%t", fix)
				}
			}
			if raw, err := os.ReadFile(path); err != nil || string(raw) != original {
				t.Fatalf("the invalid configuration was changed: %q, %v", raw, err)
			}
		})
	}
}
