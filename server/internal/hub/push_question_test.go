package hub

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Many choices: the first few, then how many more; long ones are clipped. No choices: the question alone.
func TestQuestionPushKeepsItShort(t *testing.T) {
	opts := []proto.QuestionOption{{Label: strings.Repeat("长", 40)}, {Label: "b"}, {Label: "c"}, {Label: "d"}, {Label: "e"}, {Label: "f"}}
	ix := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "选哪个？", Options: opts}}}
	body, _ := interactionPayloadIn(i18n.ZhHans, ix, "m1")["body"].(string)
	lines := strings.Split(body, "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[1], " / d 等 2 个") || strings.Contains(lines[1], strings.Repeat("长", 21)) {
		t.Fatalf("body %q", body)
	}
	ix.Questions = []proto.Question{{Question: "随便说点什么？"}}
	if body := interactionPayloadIn(i18n.ZhHans, ix, "m1")["body"]; body != "随便说点什么？" {
		t.Fatalf("free-text question body %q", body)
	}
	ix.Cwd = "/home/user/.persona/tracks/qa-private" // a health conversation's card says nothing of what it is about
	if body := interactionPayloadIn(i18n.ZhHans, ix, "m1")["body"]; strings.Contains(body.(string), "随便") {
		t.Fatalf("health card body %q", body)
	}
}

func TestNativeQuestionPushNamesTheAsker(t *testing.T) {
	ix := proto.Interaction{Kind: proto.IxQuestion, ToolName: "request_user_input", Agent: "codex",
		Questions: []proto.Question{{Question: "Which?"}}}
	if title := interactionPayloadIn(i18n.En, ix, "m1")["title"]; title != "Codex has a question" {
		t.Fatalf("Agent push title = %q", title)
	}
	for _, mode := range []string{proto.QuestionWaiting, proto.QuestionLater} {
		ix.AssistantQuestion = mode
		if title := interactionPayloadIn(i18n.En, ix, "m1")["title"]; title != "Persona has a question" {
			t.Fatalf("Assistant push title = %q", title)
		}
	}
}

// A question's push says its choices and how many questions follow, so the lock screen tells what can be picked (#4293).
// English says "1 more question", not "1 more questions" (plural forms).
// A label with a line break stays on the choices' line; a blank question leaves no empty first line.
func TestQuestionPushBody(t *testing.T) {
	two := []proto.Question{{Question: "Where to?", Options: []proto.QuestionOption{{Label: "staging"}}}, {Question: "Tell the group?"}}
	three := append(append([]proto.Question(nil), two...), proto.Question{Question: "When?"})
	for _, c := range []struct {
		name string
		l    i18n.Lang
		ix   proto.Interaction
		want string
	}{
		{"zh-Hans shows its choices", i18n.ZhHans, proto.Interaction{ID: "ix_q", Kind: proto.IxQuestion, SessionTitle: "部署",
			Questions: []proto.Question{
				{Question: "这次部署到哪？", Options: []proto.QuestionOption{{Label: "测试环境"}, {Label: "生产环境"}}},
				{Question: "要不要通知群里？", Options: []proto.QuestionOption{{Label: "要"}, {Label: "不要"}}},
			}}, "这次部署到哪？\n测试环境 / 生产环境\n还有 1 个问题"},
		{"en one more", i18n.En, proto.Interaction{Kind: proto.IxQuestion, Questions: two}, "Where to?\nstaging\n1 more question"},
		{"en two more", i18n.En, proto.Interaction{Kind: proto.IxQuestion, Questions: three}, "Where to?\nstaging\n2 more questions"},
		{"zh-Hans keeps its lines", i18n.ZhHans, proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "  ",
			Options: []proto.QuestionOption{{Label: "测试\n环境"}, {Label: "生产环境"}}}}}, "测试 环境 / 生产环境"},
	} {
		if body := interactionPayloadIn(c.l, c.ix, "m1")["body"]; body != c.want {
			t.Errorf("%s: body %q, want %q", c.name, body, c.want)
		}
	}
}
