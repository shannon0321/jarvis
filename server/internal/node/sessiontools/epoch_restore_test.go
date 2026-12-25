package sessiontools

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Restore never lowers a binding the connection has, and Persist sees every change.
func TestRestoreKeepsNewerAndPersistSeesChanges(t *testing.T) {
	var b Epochs
	var saved map[string]EpochState
	b.Persist(func(m map[string]EpochState) { saved = m })
	if err := b.Activate(assistantwire.PrepareToolsRequest{SessionID: "s", Epoch: 5}); err != nil {
		t.Fatal(err)
	}
	if saved["s"].Epoch != 5 {
		t.Fatalf("saved %v", saved)
	}
	b.Restore(map[string]EpochState{"s": {Epoch: 3, Ready: true}, "t": {Epoch: 2, Ready: true}})
	if b.Key("s") != "5" || b.Key("t") != "2" {
		t.Fatalf("keys s=%s t=%s", b.Key("s"), b.Key("t"))
	}
	if !b.Ready(assistantwire.PrepareToolsRequest{SessionID: "t", Epoch: 2}) {
		t.Fatal("a restored ready binding is not ready")
	}
}
