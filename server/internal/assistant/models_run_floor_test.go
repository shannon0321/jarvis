package assistant

import (
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// slowRunDevs answers model.run as a node whose launcher takes delay to answer would: after delay, or not at all when
// its caller's time runs out first.
type slowRunDevs struct {
	viaDevs
	mu    sync.Mutex
	delay time.Duration
	saw   []proto.ModelRunParams
}

// What a launcher's runs showed counts per computer, launcher, model and effort, for runFloorTTL after the last run.
func TestRunFloorBook(t *testing.T) {
	var b runFloorBook
	now := time.Now()
	agy, claude := runFloorKey(ai.Config{ViaMachine: "server", RunLauncher: "agy"}), runFloorKey(ai.Config{ViaMachine: "server", RunLauncher: "claude"})
	if _, ok := b.floor(agy, now); ok {
		t.Fatal("a floor before any run")
	}
	keys := map[string]bool{agy: true, claude: true}
	for _, c := range []ai.Config{
		{ViaMachine: "laptop", RunLauncher: "agy"},
		{ViaMachine: "server", RunLauncher: "agy", Model: "m-small"},
		{ViaMachine: "server", RunLauncher: "agy", Model: "m-large"},
		{ViaMachine: "server", RunLauncher: "agy", Model: "m-small", ReasoningEffort: "high"},
	} {
		if k := runFloorKey(c); keys[k] {
			t.Fatalf("%+v shares a floor with another computer, launcher, model or effort", c)
		} else {
			keys[k] = true
		}
	}
	b.note(agy, 8*time.Second, false, now)
	if _, ok := b.floor(agy, now); ok {
		t.Fatal("one unanswered wait held requests back")
	}
	b.note(agy, 9*time.Second, false, now)
	if f, ok := b.floor(agy, now); !ok || f != 8*time.Second {
		t.Fatalf("after two unanswered waits: %s %t", f, ok)
	}
	if _, ok := b.floor(claude, now); ok {
		t.Fatal("another launcher was held back")
	}
	b.note(agy, 20*time.Second, true, now)
	b.note(agy, 12*time.Second, true, now)
	b.note(agy, 30*time.Second, true, now)
	if f, ok := b.floor(agy, now); !ok || f != 12*time.Second {
		t.Fatalf("answered: %s %t, want the fastest answer", f, ok)
	}
	if _, ok := b.floor(agy, now.Add(runFloorTTL+time.Second)); ok {
		t.Fatal("still held back after runFloorTTL")
	}
	b.note(agy, 9*time.Second, false, now.Add(runFloorTTL+2*time.Second))
	if _, ok := b.floor(agy, now.Add(runFloorTTL+2*time.Second)); ok {
		t.Fatal("an expired answer still counted after a new unanswered wait")
	}
}
