package prompts

import (
	"strings"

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
		if cardExchangeInput(it) && it.From == "" && (it.Source == nil || it.Source.Kind != proto.SourceConversation) {
			meta, found := readSourceMetadata(it.Text)
			_, _, enveloped := ParsePersonaEnvelope(injectedBody(it.Text))
			_, peerMsg := PeerMessageWords(it.Text)
			if !meta.protectsUser(found) && meta.Kind != proto.SourceConversation && !enveloped && !peerMsg {
				return false
			}
		}
		return !it.Queued && hasDisplayText(it.Text)
	}
	return in.State == "supervise" ||
		!it.Queued && in.Kind == proto.InjectedFollowup && (in.State == "once" || in.State == "daily" || in.State == "interval")
}

var uiActionContext = lazyre.New(`\bkind="ui-action"`)

func cardExchangeInput(it proto.Item) bool {
	if strings.HasPrefix(it.ClientMsgID, "view-reply-") || viewActionFooterOffset(it.Text) >= 0 {
		return true
	}
	text := strings.TrimSpace(it.Text)
	for {
		loc := leadContextRe.FindStringIndex(text)
		if loc == nil {
			break
		}
		if uiActionContext.MatchString(text[:strings.IndexByte(text, '>')]) {
			return true
		}
		text = text[loc[1]:]
	}
	head, tail, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if !strings.Contains(tail, "\n- ") && !strings.HasPrefix(tail, "- ") || !strings.Contains(tail, " → ") {
		return false
	}
	return head == "My answers to your questions above:" ||
		strings.HasPrefix(head, "The assistant answered your questions for me under my rules") ||
		head == "The assistant answered your earlier questions for me. I am changing those answers now:"
}

func viewActionFooterOffset(text string) int {
	if !strings.HasSuffix(text, "</persona-action>") {
		return -1
	}
	return strings.LastIndex(text, "\n<persona-action view=")
}
