package conversation

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// RelayNotices delivers a refusal notice through the Manager's existing push path.
type RelayNotices interface {
	RelayNoticeLanguage(context.Context) i18n.Lang
	PushRelayNotice(context.Context, assistantwire.Notification)
}

func (d *Domain) NotifyRefusal(ctx context.Context, machine, to string, supervision bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	lang := d.notices.RelayNoticeLanguage(ctx)
	body := "assistant-conversations.notice_delivery_refused"
	if supervision {
		body = "assistant-conversations.supervision_delivery_refused"
	}
	d.notices.PushRelayNotice(ctx, assistantwire.Notification{DeviceID: machine, SessionID: to, Attention: assistantwire.AttentionFYI,
		Title: i18n.T(lang, "assistant-conversations.relay_delivery_failed"), Body: i18n.T(lang, body)})
}

func RelayRefusalText(language, tool, id, title, code, message string) string {
	return prompts.RenderRelayRefused(prompts.RelayRefused{Language: language, Tool: tool, ID: id, Title: title,
		Code: code, Excerpt: textfmt.Clip(textfmt.OneLine(message), 120)})
}
