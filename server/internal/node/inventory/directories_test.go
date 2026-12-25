package inventory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInventoryReusesNamesUntilChangeOrVerification(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "p")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	write := func(name string, at time.Time) {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write("a.jsonl", now)
	var d Directories
	d.Projects(root, now)
	before := d.cache[dir].names
	for range 6 {
		m, _, _ := d.Projects(root, now)
		if len(m) != 1 || &before[0] != &d.cache[dir].names[0] {
			t.Fatal("unchanged directory was enumerated")
		}
	}
	write("b.jsonl", now.Add(time.Second))
	if m, _, _ := d.Projects(root, now); len(m) != 2 {
		t.Fatal("missed change")
	}
	write("c.jsonl", now.Add(time.Second))
	if m, _, _ := d.Projects(root, now.Add(time.Minute)); len(m) != 3 {
		t.Fatal("verification missed backfill")
	}
}
