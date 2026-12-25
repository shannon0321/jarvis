package machine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRetentionProtectsCurrentOpenAndRecentLogs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "log")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"node.log", "node.log.6", "node.log.5.gz", "node.log.4", "node.log.3", "node.log.2", "node.log.1", "other.zip", "node.log.prev"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("log"), 0600); err != nil {
			t.Fatal(err)
		}
		now := time.Unix(int64(i), 0)
		if err := os.Chtimes(p, now, now); err != nil {
			t.Fatal(err)
		}
	}
	open := map[string]bool{filepath.Join(dir, "node.log.6"): true}
	budget := 100
	_, bytes, _, files, _, ok := scanLogRotations(t.Context(), dir, 2, &budget, open)
	if !ok || bytes != 6 || len(files) != 2 || filepath.Base(files[0].path) != "node.log.4" || filepath.Base(files[1].path) != "node.log.5.gz" {
		t.Fatal(files, bytes)
	}
	if err := os.WriteFile(files[0].path, []byte("changed after scan"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := files[0].Remove(open); err == nil {
		t.Fatal("changed log removed")
	}
	if err := files[1].Remove(open); err != nil {
		t.Fatal(err)
	}
	budget = 3
	if _, _, _, files, _, ok := scanLogRotations(t.Context(), dir, 2, &budget, open); ok || len(files) > 0 {
		t.Fatal("partial inventory")
	}
}
