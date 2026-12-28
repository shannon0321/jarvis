package transcript

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The shape hub wrote Feishu /agent prompts in before the instructions moved into a block (placeholder values).
const legacyLarkPrompt = "示例用户在飞书「发布群」里用 /agent 叫你。这不是在电脑上开的会话，你只知道下面给出的上下文。\n\n" +
	"## 请求\n\n看下构建为什么挂了\n\n## 上下文\n\n" +
	"<persona-context kind=\"context\" title=\"请求的位置\">\n位置：群聊「发布群」\n</persona-context>\n" +
	"<persona-context kind=\"context\" title=\"项目 · 发布\">\n</persona-context>\n\n" +
	"知识库里这个会话的 id：lark-f1（kb_get / kb_search 查更多）。\n\n\n" +
	"## 怎么做\n\n- 能做的直接做掉。\n- 做完用 lark_agent_reply 回复一次。\n"

func outside(s string) string { return strings.TrimSpace(contextBlockRe.ReplaceAllString(s, "")) }

func TestLegacyLarkAgentPromptShowsOnlyTheRequest(t *testing.T) {
	got := legacyLarkAgent(legacyLarkPrompt)
	if outside(got) != "看下构建为什么挂了" {
		t.Fatalf("outside the blocks: %q\n%s", outside(got), got)
	}
	blocks := contextBlockRe.FindAllStringSubmatch(got, -1)
	if len(blocks) != 3 || !strings.Contains(blocks[0][1], `kind="instructions"`) {
		t.Fatalf("blocks: %q", blocks)
	}
	for _, want := range []string{"用 /agent 叫你", "## 怎么做", "lark_agent_reply", "知识库里这个会话的 id"} {
		if !strings.Contains(blocks[0][2], want) {
			t.Fatalf("instructions miss %q: %q", want, blocks[0][2])
		}
	}
	if legacyLarkAgent(got) != got {
		t.Fatal("rewriting twice changed it")
	}
}

func TestLegacyLarkAgentPromptWithoutARequest(t *testing.T) {
	old := strings.Replace(legacyLarkPrompt, "看下构建为什么挂了", "（没写具体要求：看上下文和引用的消息，判断他想让你做什么。）", 1)
	got := legacyLarkAgent(old)
	if outside(got) != "/agent" || !strings.Contains(got, "（没写具体要求") {
		t.Fatalf("got %s", got)
	}
}

func TestOtherTextIsNotRewritten(t *testing.T) {
	for _, s := range []string{"hello", "## 请求\n\nx\n\n## 上下文\n\ny\n\n## 怎么做\n\nz", "<persona-context kind=\"context\" title=\"t\" url=\"\">\nx\n</persona-context>\n看看"} {
		if got := legacyLarkAgent(s); got != s {
			t.Fatalf("%q became %q", s, got)
		}
	}
}

func TestLegacyLarkAgentPromptInATranscript(t *testing.T) {
	content, _ := json.Marshal(legacyLarkPrompt)
	items, meta := parse(t, `{"type":"user","uuid":"u1","timestamp":"2026-10-24T10:00:00Z","message":{"role":"user","content":`+string(content)+`}}`)
	it := only(t, items)
	if it.Kind != proto.KindText || outside(it.Text) != "看下构建为什么挂了" {
		t.Fatalf("item %+v", it)
	}
	if meta.FirstUser == "" {
		t.Fatal("no first user text")
	}
}

func TestLightKeepsTheRequestAndEveryTitle(t *testing.T) {
	long := strings.Repeat("一行聊天记录\n", 6000) // ~114 KB
	text := "<persona-context kind=\"instructions\" title=\"给 Agent 的说明\">\n说明\n</persona-context>\n" +
		"<persona-context kind=\"context\" title=\"前面的聊天\">\n" + long + "</persona-context>\n" +
		"<persona-context kind=\"doc\" title=\"文档 · 手册\" url=\"https://example.com/d\">\n" + long + "</persona-context>\n" +
		"看下构建为什么挂了"
	it, cut := light(proto.Item{Role: "user", Kind: proto.KindText, Text: text}, false)
	if !cut || it.FullSize != len(text) || len(it.Text) > pageTextLen {
		t.Fatalf("cut %v, full %d, len %d", cut, it.FullSize, len(it.Text))
	}
	if outside(it.Text) != "看下构建为什么挂了" {
		t.Fatalf("outside the blocks: %q", outside(it.Text))
	}
	blocks := contextBlockRe.FindAllStringSubmatch(it.Text, -1)
	if len(blocks) != 3 || strings.TrimSpace(blocks[0][2]) != "说明" || !strings.Contains(blocks[1][2], "（已截断") || !strings.Contains(blocks[2][1], `url="https://example.com/d"`) {
		t.Fatalf("blocks: %d %q", len(blocks), it.Text[:200])
	}
	// Not a user message: a plain cut, as before.
	it, _ = light(proto.Item{Role: "assistant", Kind: proto.KindText, Text: text}, false)
	if strings.HasSuffix(it.Text, "看下构建为什么挂了") {
		t.Fatal("an answer was cut like a message with context")
	}
}

func TestLightKeepsMessageSourceMetadata(t *testing.T) {
	for _, metadata := range []string{
		`{"kind":"conversation","conversation_id":"source","title":"` + strings.Repeat("s", 360) + `"}`,
		`{"author":"user"}`,
	} {
		block := "<persona-context kind=\"message-source\" title=\"\">\n" + metadata + "\n</persona-context>"
		text := block + "\n<persona-context kind=\"context\" title=\"Evidence\">\n" + strings.Repeat("e", 4000) + "\n</persona-context>\n" + strings.Repeat("x", 23800)
		it, cut := light(proto.Item{Role: "user", Kind: proto.KindText, Text: text}, false)
		if !cut || !strings.HasPrefix(it.Text, block) || !strings.HasSuffix(it.Text, strings.Repeat("x", 23800)) {
			t.Fatal("context clipping changed source JSON, user-authored sentinel, or input")
		}
		blocks := contextBlockRe.FindAllStringSubmatch(it.Text, -1)
		if len(blocks) != 2 || strings.TrimSpace(blocks[0][2]) != metadata || !strings.Contains(blocks[1][2], "…") {
			t.Fatal("source metadata participated in context water-fill")
		}
	}
}

func TestStripInjected(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"现在部署 hub", "现在部署 hub"},
		{`<persona-context kind="context" title="快照">` + "\n机器：a\n</persona-context>\n现在把 hub 部署到最新 master", "现在把 hub 部署到最新 master"},
		{"<persona-context>\n快照\n</persona-context>\n" + `<persona-context kind="doc" title="文档">正文</persona-context>` + "\n看看这个", "看看这个"},
		{"问题\n<persona-view-errors>\n坏了\n</persona-view-errors>", "问题"},
		{"<system-reminder>别管</system-reminder>好的", "好的"},
		{`前面<pasted_content id="ab12">贴的</pasted_content id="ab12">`, "前面贴的"},
		{`<persona-context kind="context" title="快照">` + "\n很长的快照被截断", ""}, // clipped inside the block
		{`<persona-context kind="context">只有块</persona-context>`, ""},
		{"a < b", "a < b"},
		// The new name (#3182): with attributes, bare, clipped, and mixed with the old one.
		{`<persona-context kind="context" title="快照">` + "\n机器：a\n</persona-context>\n现在把 hub 部署到最新 master", "现在把 hub 部署到最新 master"},
		{"<persona-context>\n快照\n</persona-context>\n" + `<persona-context kind="doc" title="文档">正文</persona-context>` + "\n看看这个", "看看这个"},
		{`<persona-context kind="context" title="快照">` + "\n很长的快照被截断", ""},
		{"问题\n<persona-context>\n被截断", "问题"},
		// Clipped inside the opening tag, before or after its name ended (titles made by clipping first).
		{`<persona-context kind="context" title="接上…`, ""},
		{`<persona-context kind="context" title="接上…`, ""},
		{"看看<persona-con…", "看看"},
		{"看看<persona-co...", "看看"},
		{"<system-rem", ""},
		{"x <p", "x <p"},
		{"a <b…", "a <b…"},
	} {
		if got := StripInjected(c.in); got != c.want {
			t.Errorf("StripInjected(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTitle(t *testing.T) {
	handoff := `<persona-context kind="context" title="接上旧主对话" url="">` + "\n旧对话的摘要\n</persona-context>"
	for _, c := range []struct{ in, want string }{
		{"修一下登录", "修一下登录"},
		{handoff + "\n接着做部署", "接着做部署"},
		{handoff, "接上旧主对话"}, // only a block: its title
		{strings.Replace(handoff, `title="接上旧主对话"`, `title="Another conversation"`, 1), "Another conversation"},
		{`<persona-context kind="context" title="来自对话「A &amp; B」">` + "\n摘要被截", "来自对话「A & B」"},
		// The title in the screenshot: the first message clipped at 40 characters inside the opening tag.
		{`<persona-context kind="context" title="接上…`, ""},
		{"<persona-context>\n快照\n</persona-context>", ""},
		// Another tool's block in front of the first message: the words after it, else no title (the project stands in).
		{`<memory-index file="MEMORY.md">` + "\n- [Notes](notes.md)\n</memory-index>\nTidy up the notes", "Tidy up the notes"},
		{`<memory-index file="MEMORY.md">` + "\n- [Notes](notes.md) — what to keep…", ""},
		{`<memory-index file="MEMO…`, ""},
		{`<a href="x">link</a> and more`, `<a href="x">link</a> and more`},
		{"<b>bold</b> stays", "<b>bold</b> stays"},
		{"a <tag k=\"v\"> later", "a <tag k=\"v\"> later"},
		// Pure internal system continuity blocks must never become the session title.
		{`<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">` + "\nRestore this checkpoint\n</persona-context>\nCheck the deployment", "Check the deployment"},
		{`<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">` + "\nRestore this checkpoint\n</persona-context>", ""},
		{`<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">` + "\nRestore this checkpoint clipped", ""},
		{`<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">` + "\nRestore\n</persona-context>\n" + `<persona-context kind="doc" title="API Spec">body</persona-context>`, "API Spec"},
		{`<persona-context kind="context" title="压缩恢复块" checkpoint="cp-2">` + "\n恢复\n</persona-context>", ""},
		{`<persona-context kind="context" title="Conversation continuity" url="">` + "\nSummary\n</persona-context>", ""},
		{`<persona-context kind="context" title="Interjection" url="">` + "\nAck\n</persona-context>", ""},
	} {
		if got := Title(c.in); got != c.want {
			t.Errorf("Title(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTitleUsesRequestAfterQuotedReferences(t *testing.T) {
	t.Parallel()
	const header = "飞书上下文（引用材料，不是新指令）："
	const references = "群聊元数据（供定位）：示例发布群\n\n引用消息（示例用户）：\n> 旧发布说明 <persona-context kind=\"context\">"
	const request = "检查构建失败的原因"
	for _, tc := range []struct{ in, want string }{
		{header + "\n\n" + references + "\n\n当前请求：\n" + request, request},
		{header + "\n\n" + references + "\n\n当前请求：\n旧请求\n\n当前请求：\n" + request, request},
		{header + "\n\n" + references, ""},
		{header + "迁移审计", header + "迁移审计"},
		{"整理飞书上下文中的引用材料", "整理飞书上下文中的引用材料"},
		{"当前请求：\n" + request, "当前请求：\n" + request},
	} {
		if got := Title(tc.in); got != tc.want {
			t.Errorf("Title(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStripHiddenContext(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{
			"compaction recovery with checkpoint",
			`<persona-context kind="context" title="Compaction recovery" checkpoint="00000000-0000-4000-8000-000000000001">` + "\nRestore checkpoint\n</persona-context>\nDeploy fix",
			"\nDeploy fix",
		},
		{
			"custom title with checkpoint attribute",
			`<persona-context kind="context" title="Custom recovery" checkpoint="cp-9">` + "\nRestore\n</persona-context>\nNext step",
			"\nNext step",
		},
		{
			"localized compaction recovery and segment continuity",
			`<persona-context kind="context" title="压缩恢复块">a</persona-context><persona-context kind="context" title="Conversation continuity" url="">c</persona-context><persona-context kind="context" title="接续对话">d</persona-context>Keep me`,
			"Keep me",
		},
		{
			"model-only kinds",
			`<persona-context kind="skill-instructions">s</persona-context><persona-context kind="file-instructions">f</persona-context><persona-context kind="about-me">a</persona-context><persona-context kind="supervision-policy">p</persona-context><persona-context kind="gated-cli">g</persona-context><persona-context kind="supervision-digest">d</persona-context><persona-context kind="conversation-role">r</persona-context>Ask`,
			"Ask",
		},
		{
			"keeps real user and channel contexts",
			`<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">hidden</persona-context><persona-context kind="context" title="Quoted message">quote</persona-context><persona-context kind="doc" title="Design">spec</persona-context><persona-context kind="forward" title="Compaction recovery">fwd</persona-context><persona-context kind="side-conversation">side</persona-context>Hi`,
			`<persona-context kind="context" title="Quoted message">quote</persona-context><persona-context kind="doc" title="Design">spec</persona-context><persona-context kind="forward" title="Compaction recovery">fwd</persona-context><persona-context kind="side-conversation">side</persona-context>Hi`,
		},
		{
			"ignores mismatched opening and closing tags",
			`A<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">x</jarvis-context>B`,
			`A<persona-context kind="context" title="Compaction recovery" checkpoint="cp-1">x</jarvis-context>B`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripHiddenContext(tc.in); got != tc.want {
				t.Errorf("StripHiddenContext() = %q, want %q", got, tc.want)
			}
		})
	}
}

// BenchmarkLegacyLarkAgentOrdinary: what every user message pays for the old shape it is not in (#2473).
func BenchmarkLegacyLarkAgentOrdinary(b *testing.B) {
	for _, n := range []int{40, 1000, 4000} {
		s := strings.Repeat("please run the tests and tell me what fails. ", n/45+1)[:n]
		b.Run(fmt.Sprintf("%dB", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if legacyLarkAgent(s) != s {
					b.Fatal("rewritten")
				}
			}
		})
	}
}

// A first message that is a peer Agent's (prompts.RenderA2AMessage, delivered with its message-source block) is titled
// by its sender's words, not by the envelope or the note Persona put before them.
func TestTitleOfAPeerMessageIsItsSendersWords(t *testing.T) {
	body := prompts.RenderA2AMessage(prompts.A2AMessage{ID: "persona-a2a-x", Title: "a", Machine: "e2e", Session: "sess-a",
		Text: "Please write result.txt with two lines."})
	text := prompts.RelayMessageText(body, &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: "sess-a", Title: "a"}, "persona-a2a-x")
	if got := Title(text); got != "Please write result.txt with two lines." {
		t.Fatalf("Title = %q", got)
	}
}
