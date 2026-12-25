package dbtest

import (
	"errors"
	"os"
	"testing"
)

func TestPathIsPrivateAndStartsEmpty(t *testing.T) {
	first, second := Path(t), Path(t)
	if first == second {
		t.Fatal("two fixtures share one database path")
	}
	for _, path := range []string{first, second} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fixture already exists: %v", err)
		}
	}
}

func TestPathTurnsOnTheMigratedTemplate(t *testing.T) {
	Path(t)
	if os.Getenv(TemplateEnv) != "1" {
		t.Fatalf("%s is not set after Path", TemplateEnv)
	}
}
