package hub

// Golden tests for every prompt the hub writes: representative inputs, the output compared byte for
// byte with testdata/prompts/<name>.golden. After changing a prompt on purpose, regenerate with
//
//	UPDATE_GOLDEN=1 go test ./internal/hub -run Golden
//
// and read the diff before committing it. All inputs are placeholders.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v (UPDATE_GOLDEN=1 writes it)", name, err)
	}
	if got != string(want) {
		t.Errorf("%s differs from %s\n--- got ---\n%s\n--- want ---\n%s", name, path, got, want)
	}
}

// capturedCall is one request the fake model from replies answered.
type capturedCall struct{ System, User string }

func goldenMachines(h *Hub) {
	for _, mc := range []MachineConfig{
		{ID: "server", Name: "服务器", Kind: "local"},
		{ID: "laptop", Name: "笔记本", Kind: "ssh", SSHHost: "laptop.example"},
		{ID: "desk", Name: "台式机", Kind: "ssh"},
	} {
		m := newMachine(h, mc)
		h.machines = append(h.machines, m)
		h.byID[mc.ID] = m
	}
}

// A message to a plugin's chat app bot: plain text and text answers (WeChat), Markdown without
// answering there, what came that cannot be passed on, a picture alone.
func TestGoldenChannelMessage(t *testing.T) {
	golden(t, "channel_message.plain", prompts.RenderChannelMessage(prompts.ChannelMessage{Persona: true, Name: "微信", Owner: "示例用户",
		Plain: true, Asks: true, Text: "明天有什么会？"}))
	golden(t, "channel_message.quote_unsupported", prompts.RenderChannelMessage(prompts.ChannelMessage{Persona: true, Name: "微信", Plain: true,
		Asks: true, Text: "看下这个", Quote: "张三\n合同明天要签", Unsupported: []string{"文件「合同.pdf」", "一段视频"}}))
	golden(t, "channel_message.markdown_files", prompts.RenderChannelMessage(prompts.ChannelMessage{Persona: true, Name: "Example Chat",
		Text: "看下这个日志", Forward: "11-02 10:00 张三：构建挂了", Files: []string{"/tmp/persona-uploads/build.log"}}))
	golden(t, "channel_answer_again.feishu", prompts.RenderChannelAnswerAgain(prompts.ChannelAnswerAgain{Name: "飞书"}))
	golden(t, "channel_message.only_unsupported", prompts.RenderChannelMessage(prompts.ChannelMessage{Persona: true, Name: "微信", Plain: true,
		Asks: true, Unsupported: []string{"一段没有转写的语音"}}))
	// A plain channel that sends pictures (#11986): the model may put a picture on a line of its own, in every language.
	renderImages := func(language string) string {
		return prompts.RenderChannelMessage(prompts.ChannelMessage{Persona: true, Name: "WeChat",
			Plain: true, Asks: true, ImagesOut: true, Language: language, Text: "Show me the chart"})
	}
	english := renderImages("English")
	if renderImages("") != english {
		t.Fatal("locale changed the image instructions")
	}
	golden(t, "channel_message.images_out.en", english)
}

// A mention is public even when its turn runs in the owner's main conversation. Its origin and gathered context are
// data, and the caution not to disclose private context is in the prompt whatever language the caller has (#11130):
// the prompt is English only, so the text is the same for every language. Decode the fixture as JSON so a host without
// the new fields fails by losing behavior, rather than by failing to compile this test.
func TestChannelMentionMessageCarriesOriginAndPublicCaution(t *testing.T) {
	render := func(language string) string {
		fixture, _ := json.Marshal(map[string]any{
			"Persona": true, "Name": "Example Chat", "Language": language, "Public": true,
			"Chat": "Release chat", "Topic": "Release 1.3", "Quote": "We ship on Friday.",
			"Context": "Alice: The migration is done.", "Text": "What changed?",
		})
		var in prompts.ChannelMessage
		if err := json.Unmarshal(fixture, &in); err != nil {
			t.Fatal(err)
		}
		return prompts.RenderChannelMessage(in)
	}
	got := render("")
	golden(t, "channel_mention_message", got)
	for _, want := range []string{"Release chat", "Release 1.3", "We ship on Friday.", "The migration is done.", "What changed?",
		"other chats", "sessions", "mail", "health", "explicitly"} {
		if !strings.Contains(got, want) {
			t.Errorf("origin, context or public caution lost %q:\n%s", want, got)
		}
	}
	for _, language := range []string{"English", "zh-Hans"} {
		if other := render(language); other != got {
			t.Errorf("language %q changes the prompt text:\n%s\nwant\n%s", language, other, got)
		}
	}
}

// The user's files, copied to the agent's computer (#2437).
func TestGoldenTaskAttachments(t *testing.T) {
	golden(t, "task_attachments", prompts.RenderTaskAttachments(prompts.TaskAttachments{Copied: true,
		Files:    []string{"/home/me/.persona/uploads/terminal/2026-11-09/ab12-notes.txt"},
		Missing:  []string{"/tmp/report.pdf（over 50 MB）"},
		Pictures: []string{"/home/me/.persona/uploads/terminal/2026-11-09/cd34-screen.png"}}))
}

// The decisions a handoff carries for a todo (todo/decisions, #1618): one by hand with a reason, one from a card.
func TestTodoDecisionsGolden(t *testing.T) {
	if got := prompts.RenderTodoDecisions(prompts.TodoDecisions{Title: "x"}); got != "" {
		t.Fatalf("no decisions = %q, want nothing", got)
	}
	golden(t, "todo_decisions.two", prompts.RenderTodoDecisions(prompts.TodoDecisions{Title: `天气 App "1.3"`, Decisions: []prompts.TodoDecision{
		{N: 1, Question: "先发哪个平台？", Choice: "安卓", Reason: "iOS 审核卡住了", When: "11-04 10:02"},
		{N: 2, Question: "用哪个迁移号？", Choice: "0311", When: "11-04 11:30", Source: prompts.TodoDecisionCard, Asker: "发版 Agent"},
	}}))
}

// A node's assistant.context reads and acks the view errors of its own machine only: the hub names the machine from
// the connection, not from what the node sent (assistant/context_view_errors.go).
func TestAssistantContextViewErrorsAreTheConnectionsMachine(t *testing.T) {
	store := testDB(t)
	ctx := context.Background()
	h := newTestHub(t)
	h.store = store
	goldenMachines(h)
	connectAssistant(t, h)
	helloChanged(t, h)
	conv := "view-errors-hub-" + randomHex(4)
	if err := managerstore.New(store.DB).RecordAssistantViewErrors(ctx, conv, "server", "item-a", []string{"fallback: include a plain text summary of the card"}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	ask := func(machine string, params map[string]any) assistantwire.ContextResult {
		t.Helper()
		raw, _ := json.Marshal(params)
		res, err := nodeAsks(ctx, h.byID[machine], "assistant.context", raw)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(res)
		var out assistantwire.ContextResult
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if res := ask("laptop", map[string]any{"session_id": conv, "machine_id": "server"}); res.ViewErrors != "" {
		t.Fatalf("another machine read them: %q", res.ViewErrors)
	}
	res := ask("server", map[string]any{"session_id": conv})
	if !strings.Contains(res.ViewErrors, "fallback: include") || len(res.Receipts) != 1 {
		t.Fatalf("%+v", res)
	}
	ask("laptop", map[string]any{"session_id": conv, "machine_id": "server", "ack": res.Receipts})
	if again := ask("server", map[string]any{"session_id": conv}); again.ViewErrors != res.ViewErrors {
		t.Fatal("another machine's ack consumed them")
	}
	ask("server", map[string]any{"session_id": conv, "ack": res.Receipts})
	if after := ask("server", map[string]any{"session_id": conv}); after.ViewErrors != "" {
		t.Fatalf("after the ack %q", after.ViewErrors)
	}
}
