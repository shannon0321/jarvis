package link

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A rename left from long ago is not taken.
func TestAStaleRenameIsDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "link.json")
	b, _ := json.Marshal(renameRequest{ID: "old", Name: "x", At: time.Now().Add(-time.Hour)})
	if err := os.WriteFile(RenamePath(path), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := takeRename(path, time.Now()); ok {
		t.Fatal("a stale rename was taken")
	}
	if _, err := os.Stat(RenamePath(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a stale rename stays")
	}
}

func TestCancelRenameMatchesOnlyTheRequestID(t *testing.T) {
	t.Parallel()
	file := RenamePath(filepath.Join(t.TempDir(), "link.json"))
	for _, data := range []string{
		`{"id":"other","name":"abc","future":{"id":"abc"}}`,
		`{"id":"abc123"}`,
		`{"id":"abc"`,
	} {
		if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		cancelRename(file, "abc")
		if got, err := os.ReadFile(file); err != nil || string(got) != data {
			t.Fatalf("changed pending rename %q: got %q, %v", data, got, err)
		}
	}
	if err := os.WriteFile(file, []byte(`{"id":"a\u0062c","future":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cancelRename(file, "abc")
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("matching request remains: %v", err)
	}
}
