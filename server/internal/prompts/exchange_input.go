package prompts

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// IsExchangeInput distinguishes standalone prompts from model-only inputs.
func IsExchangeInput(it proto.Item, hasDisplayText func(string) bool) bool {
	if it.Role != "user" || it.Wake {
		return false
	}
	if it.Kind == proto.KindImage {
		return !it.Queued && it.ToolUseID == ""
	}
	if it.Kind != proto.KindText {
		return false
	}
	if it.Source != nil && (it.Source.Kind == proto.SourceSupervision || it.Source.Kind == proto.SourceRollover) {
		return true
	}
	in := TranscriptInjection(it)
	if in == nil {
		return !it.Queued && !IsLegacyCardInput(it) && hasDisplayText(it.Text)
	}
	return in.State == "supervise" ||
		!it.Queued && in.Kind == proto.InjectedFollowup && (in.State == "once" || in.State == "daily" || in.State == "interval")
}

var uiActionContext = lazyre.New(`\bkind="ui-action"`)
var cardContextRe = lazyre.New(`(?s)^\s*<(` + compat.ContextPattern() + `)\b([^>]*)>.*?</(` + compat.ContextPattern() + `)>`)
var askTodoReplyHead = lazyre.New(`^(?:🔔 At .+ you asked the user (?:with ask_user|a question); nobody answered in time and it became the to-do \S+\. You asked:|🔔 你 .+ 用 ask_user 问过用户，到点没人回，转成了待办 \S+。当时问的是：)$`) // i18n-ignore: historical assistant/ask_answer.md

// IsLegacyCardInput identifies persisted card actions that predate structured injection metadata.
func IsLegacyCardInput(it proto.Item) bool {
	if it.From != "" || it.Source != nil && it.Source.Kind == proto.SourceConversation || !cardExchangeInput(it.Text, it.ClientMsgID) {
		return false
	}
	meta, found := readSourceMetadata(it.Text)
	if meta.protectsUser(found) || meta.Kind == proto.SourceConversation {
		return false
	}
	body := injectedBody(it.Text)
	_, _, enveloped := ParsePersonaEnvelope(body)
	return !enveloped && !strings.HasPrefix(body, "(Persona: peer message from ")
}

func cardExchangeInput(text, clientMsgID string) bool {
	if strings.HasPrefix(clientMsgID, "view-reply-") || viewActionFooterOffset(text) >= 0 {
		return true
	}
	text = strings.TrimSpace(text)
	for {
		context := cardContextRe.FindStringSubmatch(text)
		if context == nil || context[1] != context[3] {
			break
		}
		if uiActionContext.MatchString(context[2]) {
			return true
		}
		text = text[len(context[0]):]
	}
	head, tail, _ := strings.Cut(strings.TrimSpace(text), "\n")
	head = strings.TrimSpace(head)
	if askTodoReplyHead.MatchString(head) {
		return strings.HasSuffix(tail, askLaterMarker) || strings.HasSuffix(tail, legacyAskLaterMarker)
	}
	answer := head == "My answers to your questions above:" ||
		strings.HasPrefix(head, "The assistant answered your questions for me under my rules") ||
		head == "The assistant answered your earlier questions for me. I am changing those answers now:" ||
		head == "关于你上面的问题，我的回答：" || // i18n-ignore: historical agents/answer.md
		strings.HasPrefix(head, "关于你上面的问题，助手按我的规则先替我答了") || // i18n-ignore: historical agents/answer.md
		head == "你前面问的问题，助手先替我答了，我现在改答：" // i18n-ignore: historical agents/reanswer.md
	if !answer {
		return false
	}
	for line := range strings.SplitSeq(tail, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") && strings.Contains(line, " → ") {
			return true
		}
	}
	return false
}

func viewActionFooterOffset(text string) int {
	if !strings.HasSuffix(text, "</persona-action>") {
		return -1
	}
	return strings.LastIndex(text, "\n<persona-action view=")
}
