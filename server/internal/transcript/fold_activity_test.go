package transcript

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestFoldActivitiesCountDistinctSuccessfulPathsAndRetainTheLatestStep(t *testing.T) {
	t.Parallel()
	call := func(i int, name string, input string, status string) []proto.Item {
		id := fmt.Sprintf("tool-%d", i)
		return []proto.Item{
			{ID: id + "#0", Seq: i, Kind: proto.KindToolUse, ToolName: name, ToolUseID: id, ToolInput: json.RawMessage(input)},
			{ID: id + "#1", Seq: i, Kind: proto.KindToolResult, ToolUseID: id, Outcome: &proto.ToolOutcome{Status: status}},
		}
	}
	var items []proto.Item
	items = append(items, call(2, "Read", `{"file_path":" /work/./src/a.go "}`, proto.OutcomeOK)...)
	items = append(items, call(3, "Read", `{"path":"/work/src/a.go"}`, proto.OutcomeOK)...)
	items = append(items, call(4, "Read", `{"file_path":"/work/missing.go"}`, proto.OutcomeDenied)...)
	items = append(items, call(5, "Edit", `{"file_path":"/work/src/a.go"}`, proto.OutcomeOK)...)
	items = append(items, call(6, "provider_patch", `{}`, proto.OutcomeOK)...)
	items[8].Facets = &proto.ItemFacets{Tool: &proto.ToolFacet{Kind: proto.ToolKindEdit,
		Locations: []proto.ToolLocation{{Path: "/work/src/a.go"}, {Path: "/work/notes.ini"}}}}
	items = append(items, call(7, "Bash", `{"description":" Run the checks \nsecond line","command":"do-not-copy"}`, proto.OutcomeFailed)...)
	items = append(items, proto.Item{ID: "pending#0", Seq: 8, Kind: proto.KindToolUse, ToolName: "Read", ToolUseID: "pending",
		ToolInput: json.RawMessage(`{"file_path":"/work/pending.go"}`)})
	page := FoldWork(items)
	if len(page) != 2 || page[0].Fold == nil || page[1].ID != "pending#0" {
		t.Fatalf("fold hid pending work: %+v", page)
	}
	want := &proto.FoldActivity{
		ReadFiles: 1, EditedFiles: 2, ReadPaths: []string{"/work/src/a.go"}, EditedPaths: []string{"/work/src/a.go", "/work/notes.ini"},
		Latest: &proto.FoldStep{Kind: "execute", Tool: "Bash", Label: "Run the checks"},
	}
	if got := page[0].Fold.Activity; !reflect.DeepEqual(got, want) {
		t.Fatalf("activity: %+v, want %+v", got, want)
	}
}

func TestFoldActivityCapsTheWirePreviewWithoutCappingDistinctCounts(t *testing.T) {
	t.Parallel()
	var items []proto.Item
	for i := range 50 {
		name := fmt.Sprintf("/work/%d/%s", i, strings.Repeat("<", 50))
		items = append(items,
			proto.Item{Kind: proto.KindToolUse, ToolName: "Read", ToolUseID: name,
				Facets: &proto.ItemFacets{Tool: &proto.ToolFacet{Kind: proto.ToolKindRead, Locations: []proto.ToolLocation{{Path: name}}}}},
			proto.Item{Kind: proto.KindToolResult, ToolUseID: name})
	}
	for i := range 20 {
		name := fmt.Sprintf("short%d", i)
		items = append(items, proto.Item{Kind: proto.KindToolUse, ToolName: "Write", ToolUseID: name,
			Facets: &proto.ItemFacets{Tool: &proto.ToolFacet{Kind: proto.ToolKindWrite, Locations: []proto.ToolLocation{{Path: name}}}}},
			proto.Item{Kind: proto.KindToolResult, ToolUseID: name})
	}
	items = append(items, proto.Item{Kind: proto.KindThinking, Text: "Check the result"})
	got := FoldWork(items)[0].Fold.Activity
	read, err := json.Marshal(got.ReadPaths)
	if err != nil {
		t.Fatal(err)
	}
	if got.ReadFiles != 50 || got.EditedFiles != 20 || !got.ReadPathsTruncated || !got.EditedPathsTruncated ||
		len(read) > foldActivityPathsBytes || len(got.EditedPaths) != foldActivityPathsMax ||
		got.Latest == nil || got.Latest.Kind != proto.KindThinking {
		t.Fatalf("encoded reads=%d bytes, activity=%+v", len(read), got)
	}
}

func TestFoldWorkRangePreservesTheOriginalBlockEdgesAndRecomputesFoldIdentity(t *testing.T) {
	t.Parallel()
	items := []proto.Item{
		{ID: "begin#0", Seq: 2, Kind: proto.KindThinking, Text: "Earlier sibling"},
		{ID: "begin#1", Seq: 2, Kind: proto.KindNotice, Text: "The former first work item has changed"},
		{ID: "begin#2", Seq: 2, Kind: proto.KindThinking, Text: "Reason about the file"},
		{ID: "begin#3", Seq: 2, Kind: proto.KindToolUse, ToolName: "Read", ToolUseID: "read", ToolInput: json.RawMessage(`{"path":"file.txt"}`)},
		{ID: "end#0", Seq: 3, Kind: proto.KindToolResult, ToolUseID: "read"},
		{ID: "end#1", Seq: 3, Kind: proto.KindText, Text: "Sibling answer"},
	}
	got, ok := FoldWorkRange(items, 2, 3, false, "begin#1", "end#0")
	if !ok || len(got) != 2 || got[0].ID != "begin#1" || got[1].ID != "fold:begin#2" ||
		got[1].Fold.ThroughID != "end#0" || got[1].Fold.Activity.ReadFiles != 1 {
		t.Fatalf("exact block range: ok=%t items=%+v", ok, got)
	}
	if _, ok := FoldWorkRange(items, 2, 3, false, "missing", "end#0"); ok {
		t.Fatal("range acknowledged a missing source block")
	}
}

func TestAFoldWithOneCallCarriesItsCommandAndNoOtherFoldDoes(t *testing.T) {
	thought := proto.Item{ID: "t", Kind: proto.KindThinking, Text: "Run the tests"}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	call := func(id, tool, input string) []proto.Item {
		return []proto.Item{
			{ID: id, Kind: proto.KindToolUse, ToolName: tool, ToolUseID: id, ToolInput: json.RawMessage(input), TS: at},
			{ID: id + "-r", Kind: proto.KindToolResult, ToolUseID: id, Text: "ok", TS: at.Add(9 * time.Second)},
			{ID: id + "-t", Kind: proto.KindThinking, TS: at.Add(time.Minute)},
		}
	}
	reported := call("a", "Bash", `{"command":"npm test"}`)
	reported[1].Outcome = &proto.ToolOutcome{Status: proto.OutcomeOK, DurationMS: new(int64(7400))}
	refused := call("a", "Bash", `{"command":"npm run deploy"}`)
	refused[1].Outcome = &proto.ToolOutcome{Status: proto.OutcomeDenied}
	early := call("a", "Bash", `{"command":"npm test"}`)
	early[1].TS = at.Add(-time.Second)
	long := strings.Repeat("测", proto.FoldCommandMax+1)
	for name, c := range map[string]struct {
		run  []proto.Item
		want *proto.FoldCommand
	}{
		"a command":                 {call("a", "Bash", `{"command":" npm test\ngit status ","description":"Test"}`), &proto.FoldCommand{Line: "npm test\ngit status", DurationMS: new(int64(9000))}},
		"a long one is cut":         {call("a", "Bash", `{"command":"`+long+`"}`), &proto.FoldCommand{Line: long[:len("测")*proto.FoldCommandMax], DurationMS: new(int64(9000))}},
		"one its runtime timed":     {reported, &proto.FoldCommand{Line: "npm test", Status: "ok", DurationMS: new(int64(7400))}},
		"one that was refused":      {refused, &proto.FoldCommand{Line: "npm run deploy", Status: "denied", DurationMS: new(int64(9000))}},
		"one with a clock set back": {early, &proto.FoldCommand{Line: "npm test"}},
		"two commands":              {append(call("a", "Bash", `{"command":"npm test"}`), call("b", "Bash", `{"command":"git status"}`)...), nil},
		"a file after a command":    {append(call("a", "Bash", `{"command":"npm test"}`), call("b", "Read", `{"file_path":"/w/a.ts"}`)...), nil},
		"a file":                    {call("a", "Read", `{"file_path":"/w/a.ts"}`), nil},
		"another tool's command":    {call("a", "mcp__desk__run", `{"command":"npm test"}`), nil},
		"a command in another form": {call("a", "Bash", `{"command":["npm","test"]}`), nil},
	} {
		t.Run(name, func(t *testing.T) {
			folded := FoldWork(append([]proto.Item{thought}, c.run...))
			if len(folded) != 1 || folded[0].Fold == nil {
				t.Fatalf("folded into %d items", len(folded))
			}
			if got := folded[0].Fold.Command; !reflect.DeepEqual(got, c.want) {
				t.Errorf("command = %+v, want %+v", got, c.want)
			}
		})
	}
}
