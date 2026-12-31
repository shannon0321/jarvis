package agy

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestRoomFinalSurvivesLegacySilenceFiltering(t *testing.T) {
	t.Parallel()
	const id = "room:room_x:line_000000000000000000000001"
	input := prompts.MessageSourceText("request", &proto.MessageSource{Kind: proto.SourceRoom, TurnID: id})
	h := empty(Ref{})
	h.mapSteps([]agyStep{
		{seq: 1, Type: "USER_INPUT", Content: input, ClientMsgID: "segment-once:" + id},
	}, time.Time{})
	// A watched transcript can append the response in a later read.
	h.mapSteps([]agyStep{
		{seq: 2, Type: "PLANNER_RESPONSE", Content: "  " + prompts.RoomSilent + "\n"},
		{seq: 3, Type: "USER_INPUT", Content: "ordinary input"},
		{seq: 4, Type: "PLANNER_RESPONSE", Content: prompts.RoomSilent},
	}, time.Time{})
	if h.Seq() != 4 || len(h.Items()) != 3 || h.Items()[1].Seq != 2 || h.Items()[1].Text != prompts.RoomSilent || h.LastText() != "" {
		t.Fatalf("tail=%d items=%d preview=%q", h.Seq(), len(h.Items()), h.LastText())
	}
}

func TestFrameOnlyRoomReplyIsAFailure(t *testing.T) {
	t.Parallel()
	const id = "room:room_x:line_000000000000000000000001"
	input := prompts.MessageSourceText("request", &proto.MessageSource{Kind: proto.SourceRoom, TurnID: id})
	h := empty(Ref{})
	h.mapSteps([]agyStep{
		{seq: 1, Type: "USER_INPUT", Content: input, ClientMsgID: "segment-once:" + id},
		{seq: 2, Type: "PLANNER_RESPONSE", Content: "<USER_REQUEST>private"},
	}, time.Time{})
	if got := h.Items(); len(got) != 2 || !got[1].IsError || got[1].Text != "" {
		t.Fatalf("expected a failed delivery receipt: %+v", got)
	}
}

func TestAgyTranscriptMapping(t *testing.T) {
	t.Parallel()
	// A conversation that reads one file.
	const issue = `{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","created_at":"2026-01-01T00:00:00Z","content":"Show the example file"}
{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","created_at":"2026-01-01T00:00:01Z","content":"I will read the example.","tool_calls":[{"name":"view_file","args":{"AbsolutePath":"/example/notes.txt"}}]}
{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-01-01T00:00:02Z","content":"sample content"}
{"step_index":3,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","created_at":"2026-01-01T00:00:03Z","content":"The file contains sample content."}
`
	// A reply with thought, commentary and a single command.
	const companion = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-05T10:00:00Z","content":"<USER_REQUEST>\nCheck files\n</USER_REQUEST>"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-05T10:00:01Z","thinking":"Listing files first","content":"I will list the directory.","tool_calls":[{"name":"run_command","args":{"CommandLine":"ls -la","toolSummary":"List files"}}]}
{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-05T10:00:02Z","content":"Created At: 2026-11-05T10:00:02Z\nOutput:\ntotal 0\n"}
`
	const edges = `{"step_index":0,"type":"PLANNER_RESPONSE","created_at":"2026-01-01","tool_calls":[{"name":"replace_file_content","args":{"TargetFile":"/tmp/a.txt","TargetContent":"old","ReplacementContent":"new"}},{"name":"multi_edit","args":{"edits":[]}},{"name":"ls","args":[1,2]},{"name":"invoke_subagent","args":{}}]}
{"step_index":1,"type":"GENERIC","created_at":"not-a-time","content":"edited","media":[{"mime_type":"image/png","uri":"steps/1/image.png"}]}
{"step_index":2,"type":"GENERIC","content":"multi-edited"}
{"step_index":3,"type":"GENERIC","content":"listed"}
{"step_index":4,"type":"GENERIC","content":"delegated"}
{"step_index":5,"type":"ERROR_MESSAGE","error":"quota"}
`
	type mapped struct {
		seq              int
		role, kind, text string
		tool, input      string
		pair             int // 0 for non-tool items
	}
	for _, tc := range []struct {
		name, fixture string
		toSeq         int
		want          []mapped
	}{
		{"issue_fixture", issue, 4, []mapped{
			{seq: 1, role: "user", kind: "text", text: "Show the example file"},
			{seq: 2, role: "assistant", kind: "text", text: "I will read the example."},
			{seq: 2, role: "assistant", kind: "tool_use", tool: "Read", input: `{"file_path":"/example/notes.txt"}`, pair: 1},
			{seq: 3, role: "user", kind: "tool_result", text: "sample content", pair: 1},
			{seq: 4, role: "assistant", kind: "text", text: "The file contains sample content."},
		}},
		{"companion_fixture", companion, 3, []mapped{
			{seq: 1, role: "user", kind: "text", text: "Check files"},
			{seq: 2, role: "assistant", kind: "thinking", text: "Listing files first"},
			{seq: 2, role: "assistant", kind: "text", text: "I will list the directory."},
			{seq: 2, role: "assistant", kind: "tool_use", tool: "Bash", input: `{"command":"ls -la","description":"List files"}`, pair: 1},
			{seq: 3, role: "user", kind: "tool_result", text: "total 0\n", pair: 1},
		}},
		{"edge_cases", edges, 6, []mapped{
			{seq: 1, role: "assistant", kind: "tool_use", tool: "Edit", input: `{"file_path":"/tmp/a.txt","new_string":"new","old_string":"old"}`, pair: 1},
			{seq: 1, role: "assistant", kind: "tool_use", tool: "MultiEdit", input: `{"edits":[]}`, pair: 2},
			{seq: 1, role: "assistant", kind: "tool_use", tool: "LS", input: `[1,2]`, pair: 3},
			{seq: 1, role: "assistant", kind: "tool_use", tool: "Agent", input: `{"description":"subagent","prompt":""}`, pair: 4},
			{seq: 2, role: "user", kind: "tool_result", text: "edited", pair: 1},
			{seq: 2, role: "assistant", kind: "image", pair: 1},
			{seq: 3, role: "user", kind: "tool_result", text: "multi-edited", pair: 2},
			{seq: 4, role: "user", kind: "tool_result", text: "listed", pair: 3},
			{seq: 5, role: "user", kind: "tool_result", text: "delegated", pair: 4},
			{seq: 6, role: "system", kind: "notice", text: "quota"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			file := agyTestFile(t, root, agyTestID, tc.fixture)
			mtime := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
			if err := os.Chtimes(file, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			history := readFixture(t, New(Dependencies{Clock: testClock{}}), Ref{root, agyTestID})
			if history.seq != tc.toSeq || len(history.items) != len(tc.want) {
				t.Fatalf("to_seq %d, items %+v", history.seq, history.items)
			}
			calls := map[string]int{}
			for i, it := range history.items {
				if it.Kind == "tool_use" {
					if it.ToolUseID == "" || calls[it.ToolUseID] != 0 {
						t.Fatalf("missing or duplicate tool-use ID: %+v", it)
					}
					calls[it.ToolUseID] = tc.want[i].pair
				}
				got := mapped{it.Seq, it.Role, it.Kind, it.Text, it.ToolName, string(it.ToolInput), calls[it.ToolUseID]}
				if got != tc.want[i] {
					t.Errorf("item %d = %+v, want %+v", i, got, tc.want[i])
				}
				if tc.name == "edge_cases" && !it.TS.Equal(mtime) {
					t.Errorf("item %d timestamp = %v, want file mtime %v", i, it.TS, mtime)
				}
			}
		})
	}
}

func TestAgyUserText(t *testing.T) {
	t.Parallel()
	older := compat.ContextNames()[0] // the older context tag name, kept in compat
	for _, tc := range []struct{ input, want string }{
		{"<USER_REQUEST>\n<persona-context>\nsnapshot\n</persona-context>\n\nHello world\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\ntime\n</ADDITIONAL_METADATA>", "Hello world"},
		{"A<persona-context>x</persona-context>\u00a0<" + older + ">y</" + older + ">B", "AB"},
		{"\ufeff</PERSONA-CONTEXT>\v</" + older + "><persona-view-errors id=\"1\">hidden</persona-view-errors>\u2028Keep this\ufeff", "Keep this"},
		{"see <system-reminder>keep me</system-reminder> and <pasted_content id=\"1\">p</pasted_content>", "see <system-reminder>keep me</system-reminder> and <pasted_content id=\"1\">p</pasted_content>"},
		{"before <persona-context unclosed and after", "before <persona-context unclosed and after"},
		{"A<persona-context>x</" + older + ">B", "A<persona-context>x</" + older + ">B"},
		{"</perſona-context>Keep this", "</perſona-context>Keep this"},
		{
			"<USER_REQUEST>\nContent of persona-context:///snapshot.txt:\n<persona-context>\nLive snapshot\n</persona-context>\n\n<persona-context kind=\"context\" title=\"Compaction recovery\" checkpoint=\"cp-1\">\nRestore this checkpoint once\n</persona-context>\nFix the deploy reload\n</USER_REQUEST>",
			"Fix the deploy reload",
		},
		{
			"<USER_REQUEST>\n<persona-context kind=\"context\" title=\"Conversation continuity\" url=\"\">\nSummary\n</persona-context>\n<persona-context kind=\"context\" title=\"Interjection\" url=\"\">\nAck\n</persona-context>\n<persona-context kind=\"doc\" title=\"Design\">\nSpec body\n</persona-context>\nReview it\n</USER_REQUEST>",
			"<persona-context kind=\"doc\" title=\"Design\">\nSpec body\n</persona-context>\nReview it",
		},
	} {
		if got := UserText(tc.input); got != tc.want {
			t.Errorf("UserText(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

// Match the companion's projection using a synthetic native first USER_INPUT record.
func TestAgyContextResourceHistory(t *testing.T) {
	t.Parallel()
	const user = "Please reply OK.\nKeep this second line."
	const label = "Content of persona-context:///snapshot.txt:\n"
	const context = "<persona-context>Attached context with /compact</persona-context>"
	for _, tc := range []struct{ name, content, want string }{
		{"native first request", "<USER_REQUEST>\n" + label + context + user + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>clock</ADDITIONAL_METADATA>", user},
		{"unwrapped resource", label + context + user, user},
		{"another Persona URI", "Content of persona-context:///other.txt:\r\n" + context + user, user},
		{"successive resources", label + context + "\n" + label + context + user, user},
		{"no prefix", user, user},
		{"literal label", label + user, label + user},
		{"other URI", "Content of file:///snapshot.txt:\n" + context + user, "Content of file:///snapshot.txt:\n" + user},
		{"similar scheme", "Content of persona-context-extra:///snapshot.txt:\n" + context + user, "Content of persona-context-extra:///snapshot.txt:\n" + user},
		{"quoted label", "Example:\n" + label + user, "Example:\n" + label + user},
		{"incomplete envelope", label + "<persona-context>unfinished", label + "<persona-context>unfinished"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, err := json.Marshal(tc.content)
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			agyTestFile(t, root, agyTestID, `{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","content":`+string(content)+"}\n")
			history := readFixture(t, New(Dependencies{Clock: testClock{}}), Ref{root, agyTestID})
			if len(history.items) != 1 || history.items[0].Role != "user" || history.items[0].Text != tc.want {
				t.Fatalf("history = %+v, want user text %q", history.items, tc.want)
			}
		})
	}
}

// Array tool arguments are bounded like any other tool input (review on #10364).
func TestAgyToolArrayArgsAreClipped(t *testing.T) {
	t.Parallel()
	big := `["` + strings.Repeat("x", 1<<20) + `"]`
	_, input := agyTool("view_file", json.RawMessage(big))
	if len(input) >= len(big) {
		t.Fatalf("array input not clipped: %d bytes", len(input))
	}
	if _, small := agyTool("view_file", json.RawMessage(`[1,2]`)); string(small) != `[1,2]` {
		t.Fatalf("small array changed: %s", small)
	}
}

// In the native transcript, a parallel call that fails at
// once is exported before its sibling's result, and a call that never got a result must not take a later one.
func TestAgyParallelResultsOutOfOrderPairWithTheirOwnCalls(t *testing.T) {
	t.Parallel()
	const early = `{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-01-01T00:00:00Z","content":"go"}
{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-01-01T00:00:01Z","tool_calls":[{"name":"run_command","args":{"CommandLine":"tail log"}},{"name":"manage_task","args":{"Action":"status"}}]}
{"step_index":3,"type":"GENERIC","status":"INVALID","created_at":"2026-01-01T00:00:02Z","content":"Error invalid tool call","error":"invalid arguments"}
`
	const late = `{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-01-01T00:00:02Z","content":"tail output"}
{"step_index":4,"type":"PLANNER_RESPONSE","created_at":"2026-01-01T00:00:03Z","tool_calls":[{"name":"view_file","args":{"AbsolutePath":"/tmp/a"}}]}
{"step_index":5,"type":"GENERIC","status":"DONE","created_at":"2026-01-01T00:00:04Z","content":"file body"}
`
	steps, before := parseAgySteps([]byte(early), agyTestID)
	if len(steps) != 3 {
		t.Fatalf("early steps = %d", len(steps))
	}
	steps, after := parseAgySteps([]byte(early+late), agyTestID)
	var order []int
	for _, s := range steps {
		order = append(order, s.seq)
	}
	if want := []int{1, 2, 3, 4, 5, 6}; !slices.Equal(order, want) {
		t.Fatalf("step order = %v, want %v: a late step keeps its place and nothing is dropped", order, want)
	}
	if after.branch != before.branch {
		t.Errorf("a late arrival is not a rewind, but the branch went from %q to %q", before.branch, after.branch)
	}
	if after.native == before.native {
		t.Errorf("watchers must learn that earlier items changed: native stayed %q", after.native)
	}
	history := mapAgySteps(steps, time.Time{}, nil)
	results := map[string]string{}
	failed := map[string]bool{}
	for _, it := range history.items {
		if it.Kind == "tool_result" {
			results[it.ToolUseID], failed[it.ToolUseID] = it.Text, it.IsError
		}
	}
	var got []string
	var uses []string
	for _, it := range history.items {
		if it.Kind == "tool_use" {
			uses = append(uses, it.ToolUseID)
			got = append(got, results[it.ToolUseID])
		}
	}
	if want := []string{"tail output", "invalid arguments", "file body"}; !slices.Equal(got, want) {
		t.Fatalf("results by call = %q, want %q", got, want)
	}
	if !failed[uses[1]] {
		t.Error("the invalid call's result is an error")
	}
}

func TestAgyCallWithoutResultDoesNotShiftLaterResults(t *testing.T) {
	t.Parallel()
	step := func(i int, typ, extra string) string {
		return `{"step_index":` + strconv.Itoa(i) + `,"type":"` + typ + `","status":"DONE","created_at":"2026-01-01T00:00:00Z"` + extra + "}\n"
	}
	calls := func(names ...string) string {
		var parts []string
		for _, n := range names {
			parts = append(parts, `{"name":"`+n+`","args":{}}`)
		}
		return `,"tool_calls":[` + strings.Join(parts, ",") + `]`
	}
	fixture := step(0, "USER_INPUT", `,"source":"USER_EXPLICIT","content":"go"`) +
		step(1, "PLANNER_RESPONSE", calls("view_file", "run_command")) +
		step(2, "GENERIC", `,"content":"first"`) + // the second call was interrupted: no result
		step(3, "USER_INPUT", `,"source":"USER_EXPLICIT","content":"again"`) +
		step(4, "PLANNER_RESPONSE", calls("view_file")) +
		step(5, "GENERIC", `,"content":"second"`) +
		step(6, "PLANNER_RESPONSE", calls("view_file", "grep_search")) +
		step(7, "SYSTEM_MESSAGE", `,"content":"a background task finished"`) +
		step(8, "GENERIC", `,"content":"third"`) +
		step(9, "GENERIC", `,"content":"fourth"`)
	steps, _ := parseAgySteps([]byte(fixture), agyTestID)
	history := mapAgySteps(steps, time.Time{}, nil)
	results := map[string]string{}
	for _, it := range history.items {
		if it.Kind == "tool_result" {
			results[it.ToolUseID] = it.Text
		}
	}
	var got []string
	for _, it := range history.items {
		if it.Kind == "tool_use" {
			got = append(got, results[it.ToolUseID])
		}
	}
	if want := []string{"first", "", "second", "third", "fourth"}; !slices.Equal(got, want) {
		t.Fatalf("results by call = %q, want %q", got, want)
	}
}

func TestAgyAssistantTextNormalizesLocalFileLinks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, input, want string }{
		{"unix_file_link", "See [notes.md](file:///work/repo/notes.md).", "See [notes.md](/work/repo/notes.md)."},
		{"line_fragment", "Check [app.go](file:///work/repo/app.go#L10-L20).", "Check [app.go](/work/repo/app.go#L10-L20)."},
		{"localhost", "[doc](file://localhost/work/repo/doc.md)", "[doc](/work/repo/doc.md)"},
		{"uppercase_and_spaces", "[a](FILE:///work/My%20Notes/a.md)", "[a](/work/My%20Notes/a.md)"},
		{"angle_brackets", `[a](<file:///work/My Notes/a.md> "title")`, `[a](</work/My Notes/a.md> "title")`},
		{"balanced_parens", `[p](file:///work/photo(1).png "shot")`, `[p](/work/photo(1).png "shot")`},
		{"image", "![chart](file:///work/repo/chart.png)", "![chart](/work/repo/chart.png)"},
		{"windows_drive", "[win](file:///C:/work/notes.md#L5)", "[win](C:/work/notes.md#L5)"},
		{"windows_encoded_colon", "[win](file:///c%3A/work/notes.md)", "[win](c:/work/notes.md)"},
		{"ref_def", `[ref]: file:///work/repo/notes.txt "Ref"`, `[ref]: /work/repo/notes.txt "Ref"`},
		{"list_continuation", "- item\n    [notes](file:///work/notes.md)", "- item\n    [notes](/work/notes.md)"},
		{"inline_code", "Use `[notes](file:///work/notes.md)` literally.", "Use `[notes](file:///work/notes.md)` literally."},
		{"fenced_code", "```md\n[notes](file:///work/notes.md)\n```\n[live](file:///work/live.md)", "```md\n[notes](file:///work/notes.md)\n```\n[live](/work/live.md)"},
		{"indented_code", "Example:\n\n    [notes](file:///work/notes.md)\n\n[live](file:///work/live.md)", "Example:\n\n    [notes](file:///work/notes.md)\n\n[live](/work/live.md)"},
		{"remote_host", "[r](file://other-host/share/notes.md)", "[r](file://other-host/share/notes.md)"},
		{"unc_double_slash", "[u](file:////server/share/notes.md)", "[u](file:////server/share/notes.md)"},
		{"hub_route", "[api](file:///api/v1/sessions)", "[api](file:///api/v1/sessions)"},
		{"query_string", "[q](file:///work/notes.md?x=1)", "[q](file:///work/notes.md?x=1)"},
		{"nul_byte", "[n](file:///work/notes%00.md)", "[n](file:///work/notes%00.md)"},
		{"relative_file", "[rel](file:notes.md)", "[rel](file:notes.md)"},
		{"escaped_bracket", `text \](file:///work/notes.md)`, `text \](file:///work/notes.md)`},
		{"unclosed_link", "See [notes](file:///work/no", "See [notes](file:///work/no"},
	} {
		if got := agyAssistantText(tc.input); got != tc.want {
			t.Errorf("%s: agyAssistantText(%q) = %q, want %q", tc.name, tc.input, got, tc.want)
		}
	}

	fixture := `{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","created_at":"2026-01-01T00:00:00Z","content":"Open [u](file:///work/u.md)"}
{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","created_at":"2026-01-01T00:00:01Z","thinking":"Check [t](file:///work/t.md)","content":"Opened [notes.md](file:///work/notes.md#L12) and ![img](file:///work/img.png).","tool_calls":[{"name":"view_file","args":{"AbsolutePath":"/work/notes.md"}}]}
{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-01-01T00:00:02Z","content":"[out](file:///work/out.md)"}
`
	steps, _ := parseAgySteps([]byte(fixture), agyTestID)
	history := mapAgySteps(steps, time.Time{}, nil)
	if len(history.items) != 5 {
		t.Fatalf("items = %+v", history.items)
	}
	if history.items[0].Text != "Open [u](file:///work/u.md)" {
		t.Errorf("user text = %q", history.items[0].Text)
	}
	if history.items[1].Text != "Check [t](file:///work/t.md)" {
		t.Errorf("thinking text = %q", history.items[1].Text)
	}
	if history.items[2].Text != "Opened [notes.md](/work/notes.md#L12) and ![img](/work/img.png)." {
		t.Errorf("assistant text = %q", history.items[2].Text)
	}
	if history.items[4].Text != "[out](file:///work/out.md)" {
		t.Errorf("tool output = %q", history.items[4].Text)
	}
}

func TestAgyInterruptedErrorNoteIsDropped(t *testing.T) {
	t.Parallel()
	const afterSystem = `{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","created_at":"2026-01-01T00:00:00Z","content":"run task"}
{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","created_at":"2026-01-01T00:00:01Z","content":"Working on it."}
{"step_index":2,"type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-01-01T00:00:02Z","content":"background notice"}
{"step_index":3,"type":"ERROR_MESSAGE","source":"SYSTEM","status":"DONE","created_at":"2026-01-01T00:00:03Z","error":"The stream was interrupted. Please continue the task you were working on."}
`
	steps, _ := parseAgySteps([]byte(afterSystem), agyTestID)
	stopped := mapAgySteps(steps, time.Time{}, nil)
	if stopped.seq != 4 {
		t.Fatalf("stopped seq = %d, want 4", stopped.seq)
	}
	var stoppedTexts []string
	for _, it := range stopped.items {
		if it.Wake {
			t.Fatalf("interrupted stop note must not trigger a wake notice: %+v", it)
		}
		stoppedTexts = append(stoppedTexts, it.Text)
	}
	if want := []string{"run task", "Working on it."}; !slices.Equal(stoppedTexts, want) {
		t.Fatalf("stopped items = %q, want %q", stoppedTexts, want)
	}

	const fixture = `{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","created_at":"2026-01-01T00:00:00Z","content":"run task"}
{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","created_at":"2026-01-01T00:00:01Z","tool_calls":[{"name":"run_command","args":{"CommandLine":"sleep 10"}}]}
{"step_index":2,"type":"ERROR_MESSAGE","source":"SYSTEM","status":"DONE","created_at":"2026-01-01T00:00:02Z","content":"The stream was interrupted."}
{"step_index":3,"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","created_at":"2026-01-01T00:00:03Z","content":"try again"}
{"step_index":4,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","created_at":"2026-01-01T00:00:04Z","tool_calls":[{"name":"view_file","args":{"AbsolutePath":"/tmp/a"}}]}
{"step_index":5,"type":"GENERIC","status":"DONE","created_at":"2026-01-01T00:00:05Z","content":"file body"}
{"step_index":6,"type":"ERROR_MESSAGE","source":"SYSTEM","status":"DONE","created_at":"2026-01-01T00:00:06Z","error":"The stream was interrupted: 503 unavailable"}
`
	steps, _ = parseAgySteps([]byte(fixture), agyTestID)
	history := mapAgySteps(steps, time.Time{}, nil)
	if history.seq != 7 {
		t.Fatalf("seq = %d, want 7", history.seq)
	}
	var texts []string
	var uses []string
	results := map[string]string{}
	for _, it := range history.items {
		if it.Kind == "tool_use" {
			uses = append(uses, it.ToolUseID)
		}
		if it.Kind == "tool_result" {
			results[it.ToolUseID] = it.Text
		}
		if it.Kind == "text" || it.Kind == "notice" {
			texts = append(texts, it.Text)
		}
	}
	wantTexts := []string{"run task", "try again", "The stream was interrupted: 503 unavailable"}
	if !slices.Equal(texts, wantTexts) {
		t.Fatalf("text items = %q, want %q", texts, wantTexts)
	}
	if len(uses) != 2 || results[uses[0]] != "" || results[uses[1]] != "file body" {
		t.Fatalf("tool call pairing after interrupt = uses:%v results:%v", uses, results)
	}
}

func agyTool(name string, raw json.RawMessage) (string, json.RawMessage) {
	it := proto.Item{Facets: &proto.ItemFacets{Native: &proto.NativeRef{}}}
	mapCall(&nativeCall{Name: name, Args: raw}, &it)
	return it.ToolName, it.ToolInput
}

func TestAgyProjectsPersonaUploadsOnceAndKeepsNativeOnlyMedia(t *testing.T) {
	root := t.TempDir()
	brain := "/fixture/brain/" + agyTestID + "/.user_uploaded/"
	input := "Inspect these.\n\n<attached_images>\n/fixture/uploads/one.png\n/fixture/uploads/two.png\n</attached_images>"
	data, err := json.Marshal(map[string]any{
		"step_index": 0, "type": "USER_INPUT", "source": "USER_EXPLICIT", "client_msg_id": "message-1",
		"content": "<USER_REQUEST>" + input + "</USER_REQUEST>",
		"media": []map[string]string{
			{"mime_type": "image/jpeg", "uri": brain + "uploaded_media_0_native.jpg"},
			{"mime_type": "image/jpeg", "uri": brain + "uploaded_media_1_native.jpg"},
			{"mime_type": "image/jpeg", "uri": brain + "uploaded_media_2_extra.jpg"},
			{"mime_type": "image/jpeg", "uri": "/fixture/brain/other/.user_uploaded/uploaded_media_0_other.jpg"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	agyTestFile(t, root, agyTestID, string(data)+"\n")
	history := readFixture(t, New(Dependencies{Clock: testClock{}}), Ref{root, agyTestID})
	if len(history.items) != 3 || history.items[0].Text != input || len(AttachedImagePaths(history.items[0].Text)) != 2 ||
		!strings.HasSuffix(history.items[1].ID, "#media2") || !strings.HasSuffix(history.items[2].ID, "#media3") {
		t.Fatalf("projected the wrong input or media: %+v", history.items)
	}
}

func TestAgyNativeMediaIsKeptWhenUserRequestExcludesUploadMetadata(t *testing.T) {
	root := t.TempDir()
	upload := "/fixture/brain/" + agyTestID + "/.user_uploaded/picture.jpeg"
	other := "/fixture/brain/another-session/.user_uploaded/other.jpeg"
	data, err := json.Marshal(map[string]any{
		"step_index": 0, "type": "USER_INPUT", "source": "USER_EXPLICIT",
		"content": "<USER_REQUEST>Inspect this picture.</USER_REQUEST>\n<ADDITIONAL_METADATA>" + upload + "</ADDITIONAL_METADATA>",
		"media": []map[string]string{
			{"mime_type": "image/jpeg", "uri": upload},
			{"mime_type": "image/jpeg", "uri": other},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	agyTestFile(t, root, agyTestID, string(data)+"\n")
	history := readFixture(t, New(Dependencies{Clock: testClock{}}), Ref{root, agyTestID})
	got := history.items[0]
	if got.Text != "Inspect this picture.\n\n<attached_images>\n"+upload+"\n</attached_images>" ||
		got.Facets.Native.Type != "USER_INPUT" || got.Facets.Input.Via != proto.InputViaTyped {
		t.Fatalf("user input did not retain just its native upload: %+v", got)
	}
}

func TestAgyProjectsWrappedPersonaCollaboration(t *testing.T) {
	t.Parallel()
	const raw = `{"step_index":0,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"persona","ToolName":"a2a_create","Arguments":{"prompt":"Check sample","launcher":"codex"}}},{"name":"call_mcp_tool","args":{"ServerName":"persona","ToolName":"a2a_send","Arguments":"{\"session_id\":\"codex-peer\",\"text\":\"Keep the session open\"}"}},{"name":"call_mcp_tool","args":{"ServerName":"external","ToolName":"a2a_create","Arguments":{"prompt":"Other"}}}]}
{"step_index":1,"type":"GENERIC","status":"DONE","content":"{\"machine_id\":\"example-computer\",\"session_id\":\"codex-peer\",\"title\":\"Sample review\"}"}
{"step_index":2,"type":"GENERIC","status":"DONE","content":"{\"machine_id\":\"example-computer\",\"session_id\":\"codex-peer\",\"delivery\":\"delivered\",\"input_id\":\"example-input\"}"}
{"step_index":3,"type":"GENERIC","status":"DONE","content":"Other"}
`
	steps, _ := parseAgySteps([]byte(raw), agyTestID)
	history := mapAgySteps(steps, time.Time{}, nil)
	var facets []*proto.CollaborationFacet
	for _, item := range history.items {
		if facet := item.Facets.Collaboration; facet != nil {
			facets = append(facets, facet)
		}
	}
	if len(facets) != 4 || facets[0].Kind != "create" || facets[0].Launcher != "codex" ||
		facets[1].Kind != "send" || facets[1].Text != "Keep the session open" ||
		facets[2].Status != "started" || facets[2].TargetMachine != "example-computer" ||
		facets[3].Status != "delivered" || facets[3].TargetSessionID != "codex-peer" || facets[3].InputID != "example-input" {
		t.Fatalf("unexpected collaboration facets: %+v", facets)
	}
}

func TestAgyRolloverKeepsOnlyTheHandoffOnTheTranscript(t *testing.T) {
	t.Parallel()
	const seed = "<persona-context kind=\"context\" title=\"Conversation continuity\" checkpoint=\"example\">\nSession rollover handoff from previous main session example (2026-01-01T00:00:00Z).\n## Live State Snapshot\n</persona-context>"
	const request = "<persona-context kind=\"context\" title=\"Conversation continuity\" checkpoint=\"example\">Prepare a private handoff</persona-context>"
	const raw = "<USER_REQUEST>\n" + request + "\n" + seed + "\n\nContinue\n</USER_REQUEST>"
	var h Projection
	h.mapSteps([]agyStep{{Type: "USER_INPUT", Content: raw, seq: 1, key: "example"}}, time.Time{})
	if len(h.items) != 1 || h.items[0].Text != seed+"\n\nContinue" || h.usage.first != "Continue" || UserText(raw) != "Continue" {
		t.Fatalf("checkpoint, title or binding: %+v / %q", h.items, h.usage.first)
	}
}

func TestPlannerResponseDoesNotInventAnotherTurn(t *testing.T) {
	t.Parallel()
	h := empty(Ref{})
	h.mapSteps([]agyStep{
		{seq: 1, Type: "USER_INPUT", Content: "<USER_REQUEST>Send it</USER_REQUEST>"},
		{seq: 2, Type: "PLANNER_RESPONSE", Content: "Sent.\n\nuser\n<USER_REQUEST>\n<persona-context>board</persona-context>\nSupervision: a task needs you\n</USER_REQUEST>\n<ADDITIONAL_METADATA>clock</ADDITIONAL_METADATA>"},
		{seq: 3, Type: "USER_INPUT", Content: "<USER_REQUEST>Real next input</USER_REQUEST>"},
	}, time.Time{})
	items := h.Items()
	if len(items) != 3 || items[1].Text != "Sent." || items[2].Text != "Real next input" || h.LastText() != "Sent." {
		t.Fatalf("items=%+v preview=%q", items, h.LastText())
	}
}
