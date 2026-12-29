package transcript

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestUserInputPositionsCountsInputsNotTurns(t *testing.T) {
	source := &proto.MessageSource{Kind: proto.SourceConversation}
	text := func(id string, seq int, value string) proto.Item {
		return proto.Item{ID: id, Seq: seq, Role: "user", Kind: proto.KindText, Text: value}
	}
	first := text("same-a#0", 1, "Repeated input")
	queued := text("same-b#0", 2, "Repeated input")
	queued.Queued = true
	auto := text("auto#0", 3, "Scheduled input")
	auto.Source = source
	peer := text("peer#0", 4, "Peer input")
	peer.From = "example-peer"
	wake := text("wake#0", 5, "Wake input")
	wake.Wake = true
	unknown := text("unknown#0", 6, "Unknown source")
	unknown.Source = &proto.MessageSource{Kind: "future-source"}
	protected := text("protected#0", 7, prompts.MessageSourceText("An authored input with context", nil))
	protected.ClientMsgID = "synthetic-send"
	img := proto.Item{ID: "picture#0", Seq: 8, Role: "user", Kind: proto.KindImage}
	imageSibling := img
	imageSibling.ID = "picture#1"
	toolImage := img
	toolImage.ID = "tool-image#0"
	toolImage.Seq = 9
	toolImage.ToolUseID = "tool"
	autoImg := img
	autoImg.ID = "auto#1"
	autoImg.Seq = 3
	card := text("card#0", 12, "Selected an option")
	card.ClientMsgID = "view-reply-example"
	inputs := []proto.Item{first, queued, auto, autoImg, peer, wake, unknown, protected, img, imageSibling, toolImage, text("loop#0", 10, "/loop check again"), text("empty#0", 11, " "), card}
	want := []proto.UserInputPosition{
		{ID: first.ID, Seq: 1, Preview: "Repeated input"},
		{ID: queued.ID, Seq: 2, Preview: "Repeated input"},
		{ID: protected.ID, Seq: 7, Preview: "An authored input with context"},
		{ID: img.ID, Seq: 8, AttachmentsOnly: 2, ImageOnly: true},
	}
	if got := UserInputPositions(inputs); !reflect.DeepEqual(got, want) {
		t.Fatalf("positions %v, want %v", got, want)
	}
}

func TestUserInputsIncludesColdCompactedHistoryAndRewrite(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "synthetic.jsonl")
	var content strings.Builder
	const turns = 56
	for i := 1; i <= turns; i++ {
		var message any = fmt.Sprintf("Synthetic input %03d\n%s", i, strings.Repeat("details ", 40))
		switch i {
		case 1:
			message = []map[string]any{
				{"type": "text", "text": "[Image #1]\n> Quoted text\n<pasted_content>Compare the samples</pasted_content>\nMore details"},
				{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "AA=="}},
			}
		case 2:
			message = "<attached_images>\n/work/fixture.png\n</attached_images>"
		case 3:
			message = "<persona-context kind=\"conversation-role\">Hidden instructions</persona-context>\n" + strings.Repeat("示🙂", 80)
		case 4:
			message = "> " + strings.Repeat("q", pageTextLen) + "\nFind the answer past the quoted passage"
		}
		record := map[string]any{"type": "user", "uuid": fmt.Sprintf("input-%03d", i), "message": map[string]any{"role": "user", "content": message}}
		b, _ := json.Marshal(record)
		content.Write(b)
		content.WriteByte('\n')
		content.WriteString(fmt.Sprintf(`{"type":"assistant","uuid":"answer-%03d","message":{"role":"assistant","content":[{"type":"text","text":"Synthetic answer"}]}}`+"\n", i))
		if i%6 == 0 {
			content.WriteString(`{"type":"system","subtype":"compact_boundary","content":"Synthetic compaction"}` + "\n")
		}
		if i == 3 {
			for j, body := range []string{
				prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{ID: "demo-task", Title: "Fixture review"}}}),
				prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_example", Question: "Ready?", Answer: "Yes"}),
				prompts.PersonaAuthoredText("Private system instruction"),
				"<SYSTEM_MESSAGE>Internal notice</SYSTEM_MESSAGE>",
				"<persona-context kind=\"engine-switch\" from=\"claude\" to=\"codex\">Internal handoff</persona-context>",
			} {
				b, _ := json.Marshal(map[string]any{"type": "user", "uuid": fmt.Sprintf("internal-%d", j), "message": map[string]any{"role": "user", "content": body}})
				content.Write(b)
				content.WriteByte('\n')
			}
		}
	}
	if err := os.WriteFile(path, []byte(content.String()), 0600); err != nil {
		t.Fatal(err)
	}
	f := NewParsedFile(path, Sources{WindowBytes: 512})
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	initial, _, _ := f.PageTurns(0, 2, 2000)
	if got := len(UserInputPositions(initial)); got != 2 {
		t.Fatalf("tail inputs = %d", got)
	}
	index, err := f.UserInputs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if index.Total != turns || len(index.Inputs) != turns || index.Inputs[0].ID != "input-001#0" {
		t.Fatalf("index %+v", index)
	}
	first, picture, chinese := index.Inputs[0], index.Inputs[1], index.Inputs[2]
	if first.Preview != "Compare the samples" || first.AttachmentsOnly != 0 || picture.Preview != "" ||
		picture.AttachmentsOnly != 1 || !picture.ImageOnly || chinese.Preview != strings.Repeat("示🙂", 39)+"示…" {
		t.Fatalf("older inputs: %+v %+v %+v", first, picture, chinese)
	}
	if got := index.Inputs[3].Preview; got != "Find the answer past the quoted passage" {
		t.Fatalf("preview after a long quote = %q", got)
	}
	warm := NewParsedFile(path, Sources{WindowBytes: 1 << 20})
	if _, err := warm.Refresh(); err != nil {
		t.Fatal(err)
	}
	loaded, err := warm.UserInputs(t.Context())
	if err != nil || !reflect.DeepEqual(loaded.Inputs, index.Inputs) {
		t.Fatalf("warm index differs from cold index: %v", err)
	}
	raw, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"details", "Quoted text", "/work/", "Hidden instructions", "Private system instruction", "Internal notice", "Internal handoff", "internal-"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("%q appeared in the index", private)
		}
	}
	if err := os.WriteFile(path, []byte(`{"type":"user","uuid":"replacement","message":{"role":"user","content":"A new synthetic history"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	replaced, err := f.UserInputs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if replaced.Total != 1 || replaced.History == index.History {
		t.Fatalf("rewrite %+v", replaced)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.UserInputs(ctx); err == nil {
		t.Fatal("cancelled scan returned a total")
	}
}

func TestUserInputsExcludeLegacyCardActions(t *testing.T) {
	t.Parallel()
	const owner = "Compare the options."
	const uiAction = `<persona-context kind="ui-action">card</persona-context>` + "\nDelegate the example task."
	const viewReply = "Selected an option.\n" + `<persona-action view="example" action="choose">{"values":{}}</persona-action>`
	legacy := func(text string) string {
		text, _ = prompts.BeforePersonaAuthorship(text)
		return prompts.StripPersonaEnvelope(text)
	}
	answer := legacy(prompts.RenderAgentAnswer(prompts.AgentAnswer{Language: "English", Items: []prompts.AgentAnswerItem{{Question: "Which option?", Answer: "A"}}}))
	contents := []string{
		uiAction,
		compat.LegacyContextTags(uiAction),
		viewReply,
		answer,
		"关于你上面的问题，我的回答：\n- 选哪项？ → A",
		legacy(prompts.RenderAskTodoAnswer(prompts.AskTodoAnswer{When: "01-01 00:00", TodoID: "example", Questions: []string{"Ready?"}, Choices: []prompts.AskTodoChoice{{Question: "Ready?", Choice: "Yes"}}})),
		owner,
		prompts.ProtectUserMessage(viewReply),
		prompts.ProtectUserMessage(answer),
	}
	for _, tc := range []struct {
		dialect string
		window  int64
	}{{"claude", 256}, {"codex", 1 << 20}} {
		t.Run(tc.dialect, func(t *testing.T) {
			var lines strings.Builder
			for i, body := range contents {
				id := fmt.Sprintf("fixture-%d", i)
				if tc.dialect == "claude" {
					fmt.Fprintf(&lines, `{"type":"user","uuid":%q,"message":{"role":"user","content":%q}}`+"\n", id, body)
				} else {
					fmt.Fprintf(&lines, `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":%q,"content":[{"type":"text","text":%q}]}}}`+"\n", id, body)
				}
			}
			path := filepath.Join(t.TempDir(), "example.jsonl")
			if err := os.WriteFile(path, []byte(lines.String()), 0600); err != nil {
				t.Fatal(err)
			}
			f := NewParsedFile(path, Sources{WindowBytes: tc.window})
			if _, err := f.Refresh(); err != nil {
				t.Fatal(err)
			}
			index, err := f.UserInputs(t.Context())
			if err != nil || index.Total != 3 || index.Inputs[0].Preview != owner ||
				index.Inputs[1].Preview != "Selected an option." || index.Inputs[2].Preview != "My answers to your questions above:" {
				t.Fatalf("legacy index = %+v, %v", index, err)
			}
		})
	}
}

func TestDeliveredDecisionsStayOutOfOwnerPositionsAndPageBoundaries(t *testing.T) {
	t.Parallel()
	receipt := prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_example", Question: "Ready?", Answer: "Yes"})
	marked := prompts.PersonaAuthoredText(receipt)
	items := []proto.Item{
		{ID: "old", Seq: 1, Role: "user", Kind: proto.KindText, Text: receipt},
		{ID: "legacy-replay", Seq: 2, Role: "user", Kind: proto.KindText, Text: receipt, ClientMsgID: "segment-once:dcr_odc_example_1"},
		{ID: "current-replay", Seq: 3, Role: "user", Kind: proto.KindText, Text: marked, ClientMsgID: "opaque-receipt"},
		{ID: "wake", Seq: 4, Role: "user", Kind: proto.KindText, Text: prompts.RenderExecutionNotice("execution-example", false), ClientMsgID: "different-receipt"},
		{ID: "quoted", Seq: 5, Role: "user", Kind: proto.KindText, Text: prompts.ProtectUserMessage(marked), ClientMsgID: "segment-once:dcr_odc_example_1"},
	}
	if got := UserInputPositions(items); len(got) != 1 || got[0].ID != "quoted" {
		t.Fatalf("positions: %+v", got)
	}
	for _, it := range items {
		if owner := it.ID == "quoted"; IsVisibleExchange(it) != owner || IsPagePrompt(it) != owner {
			t.Fatalf("exchange and page boundaries disagree for %s", it.ID)
		}
	}
}
