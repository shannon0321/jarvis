package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCopyConversationKeepsTranscriptWhenAssetCopyFails(t *testing.T) {
	t.Parallel()
	from, to := t.TempDir(), t.TempDir()
	const id = "fixture-session"
	const assetDir = "tool-results"
	create := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(from, id, assetDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(to, id), 0o700); err != nil {
		t.Fatal(err)
	}
	create(filepath.Join(from, id, assetDir, "test.txt"), "fixture tool result")
	create(filepath.Join(from, id+".jsonl"), "new transcript")
	dest := filepath.Join(to, id+".jsonl")
	create(dest, "old transcript")
	create(filepath.Join(to, id, assetDir), "obstructed")
	if err := CopyConversation(from, to, id); err == nil {
		t.Fatal("copied a transcript after the asset directory failed")
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "old transcript" {
		t.Fatalf("destination = %q, %v", data, err)
	}
}
