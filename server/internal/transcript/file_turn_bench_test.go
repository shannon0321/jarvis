package transcript

import (
	"strconv"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func BenchmarkTurnSnapshotAfterAppend(b *testing.B) {
	const turns, itemsPerTurn, batch = 500, 100, 256
	items := make([]proto.Item, turns*itemsPerTurn, turns*itemsPerTurn+batch)
	for i := range turns {
		turn := strconv.Itoa(i)
		facets := &proto.ItemFacets{TurnID: turn}
		for j := range itemsPerTurn {
			seq := i*itemsPerTurn + j + 1
			item := proto.Item{Seq: seq, TS: time.Unix(int64(seq), 0), Kind: proto.KindText, Facets: facets}
			switch j % 5 {
			case 1:
				item.Kind = proto.KindThinking
			case 2:
				item.Kind = proto.KindToolUse
			case 3:
				item.Kind = proto.KindToolResult
			}
			switch j {
			case 0:
				item.Facets = &proto.ItemFacets{TurnID: turn, Plan: &proto.PlanFacet{
					Mode: proto.TurnPlanModeReplace,
					Entries: []proto.PlanEntry{{Title: "Check input", Status: proto.PlanEntryStatusCompleted},
						{Title: "Run the suite", Status: proto.PlanEntryStatusInProgress}},
				}}
			case 20, 85:
				status := proto.TaskStatusRunning
				if j == 85 {
					status = proto.TaskStatusCompleted
				}
				item.Facets = &proto.ItemFacets{TurnID: turn, Task: &proto.TaskFacet{
					ID: turn, Kind: proto.TaskKindShell, Status: status,
				}}
			case 99:
				item.Kind = proto.KindTurnDuration
			}
			items[seq-1] = item
		}
	}

	var f File
	reset := func() {
		f = File{items: items, lines: len(items)}
		f.TurnSnapshot()
	}
	reset()
	progress := &proto.ItemFacets{TurnID: "active", Progress: &proto.ProgressFacet{Phase: proto.ProgressPhaseStatus, Title: "Checking the suite"}}
	b.ReportAllocs()
	for b.Loop() {
		if len(f.items) == cap(items) {
			b.StopTimer()
			reset()
			b.StartTimer()
		}
		f.lines++
		f.items = append(f.items, proto.Item{Seq: f.lines, TS: time.Unix(int64(f.lines), 0), Facets: progress})
		f.TurnSnapshot()
	}
}
