package execution

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestExecutionThresholdsAndReplay(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tool := range []string{"Read", "functions.exec_command", "mcp__persona__watch_list"} {
		t.Run(tool, func(t *testing.T) {
			d := New(func() time.Time { return now })
			key := Key{Machine: "computer", Session: "session"}
			for i := 1; i <= HardLimit; i++ {
				items := pair(now, i*2, tool, "unchanged")
				want := NoAction
				switch i {
				case SoftLimit:
					want = Warn
				case HardLimit:
					want = Pause
				}
				if got, count := d.Observe(key, "generation", items, HardLimit); got != want || count != i {
					t.Fatalf("observation %d = %v, %d; want %v, %d", i, got, count, want, i)
				}
				if got, _ := d.Observe(key, "generation", items, HardLimit); got != NoAction {
					t.Fatalf("replay triggered %v", got)
				}
			}
			d.Reset(key)
			if got, count := d.Observe(key, "generation", pair(now, 2*HardLimit, tool, "unchanged"), HardLimit); got != NoAction || count != 0 {
				t.Fatalf("resume replay = %v, %d", got, count)
			}
		})
	}
}

func TestExecutionWindowProgressAndInjectedReminder(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	d := New(func() time.Time { return now })
	key := Key{Machine: "computer", Session: "session"}
	var batch []proto.Item
	for n := 1; n <= SoftLimit; n++ {
		batch = append(batch, pair(now, 2*n, "Read", "old")...)
	}
	if got, _ := d.Observe(key, "generation", batch, HardLimit); got != Warn {
		t.Fatalf("soft threshold = %v", got)
	}
	injection := proto.Item{Seq: 2*SoftLimit + 2, TS: now, Role: "user", Kind: proto.KindText, Text: prompts.RenderExecutionNotice("example", false)}
	d.Observe(key, "generation", []proto.Item{injection}, HardLimit)
	if _, count := d.Observe(key, "generation", pair(now, injection.Seq+1, "Read", "old"), HardLimit); count != SoftLimit+1 {
		t.Fatalf("execution notice reset the streak: %d", count)
	}
	if got, count := d.Observe(key, "generation", pair(now, 20, "Read", "new result"), HardLimit); got != NoAction || count != 1 {
		t.Fatalf("changed output = %v, %d", got, count)
	}
	now = now.Add(window + time.Second)
	if got, count := d.Observe(key, "generation", pair(now, 22, "Read", "new result"), HardLimit); got != NoAction || count != 1 {
		t.Fatalf("expired output = %v, %d", got, count)
	}
	for n := 12; n < 12+HardLimit; n++ {
		items := pair(now, 2*n, "functions.exec_command", "still running")
		items[1].Outcome = &proto.ToolOutcome{Status: proto.OutcomeBackground}
		if got, count := d.Observe(key, "generation", items, HardLimit); got != NoAction || count != 0 {
			t.Fatalf("background job counted as an observation: %v, %d", got, count)
		}
	}
}

func pair(at time.Time, seq int, tool, output string) []proto.Item {
	id := fmt.Sprint(seq)
	return []proto.Item{
		{Seq: seq, TS: at, Kind: proto.KindToolUse, ToolUseID: id, ToolName: tool, ToolInput: json.RawMessage(`{"cmd":"git status --short"}`)},
		{Seq: seq + 1, TS: at, Kind: proto.KindToolResult, ToolUseID: id, Text: output},
	}
}
