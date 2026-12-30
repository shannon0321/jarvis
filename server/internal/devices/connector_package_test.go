package devices

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/update"
)

func TestSourceConnectorIsPinnedToConfirmedPackage(t *testing.T) {
	home := t.TempDir()
	read := func() (string, string, error) { return sourceConnector(home, "darwin", "arm64") }
	if file, _, err := read(); err != nil || file != "" {
		t.Fatal("unmanaged installation lost legacy discovery")
	}
	path := "releases/hub/fixture/nodes/darwin-arm64/persona-link"
	file := filepath.Join(home, path)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("connector"), 0700); err != nil {
		t.Fatal(err)
	}
	sum, err := fileSHA256(file)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("c", 64)
	record := map[string]string{"path": path, "input_key": key, "version": key, "file_sha256": sum}
	packages := map[string]any{"darwin-arm64": map[string]any{"persona-link": record}}
	if err := update.Save(filepath.Join(home, "releases/hub/source-state.json"), map[string]any{"active": map[string]any{"packages": packages}}); err != nil {
		t.Fatal(err)
	}
	if got, version, err := read(); err != nil || got != file || version != key {
		t.Fatalf("%q %q %v", got, version, err)
	}
	if err := os.WriteFile(file, []byte("different"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := read(); !errors.Is(err, errNoConnector) {
		t.Fatalf("tamper accepted: %v", err)
	}
}
