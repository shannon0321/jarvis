package channels

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Asks commits ask progress under the channel state lock and resolves through
// the hub using the original action authorized for this message.
type Asks interface {
	HasWaitingAsk(context.Context, string) bool
	PendingInteractionIDs(context.Context) map[string]bool
	BeginAnswer(string, string, i18n.Lang, map[string]bool) AnswerAttempt
	TakeLateAnswer(string, string, bool) bool
	ResolveAnswer(context.Context, string, string, proto.Resolution, string) (bool, error)
	EndAnswer(string, AnswerAttempt, bool) int
}

type AnswerAttempt struct {
	Ask        *channel.Ask
	Resolution proto.Resolution
	Done       bool
	Reply      string
}

func (d *Domain) Answer(ctx context.Context, id string, m channel.Message, text, action string) bool {
	if text == "" {
		return false
	}
	if !d.asks.HasWaitingAsk(ctx, id) {
		return d.answerLate(ctx, id, m, text)
	}
	pending := d.asks.PendingInteractionIDs(ctx)
	lang := d.incoming.Language(ctx)
	if pending == nil {
		return false
	}
	attempt := d.asks.BeginAnswer(id, text, lang, pending)
	if attempt.Ask == nil {
		return d.answerLate(ctx, id, m, text)
	}
	reply := func(text string) { _ = d.incoming.Tell(ctx, id, m.ID, text, channel.OutNote) }
	if !attempt.Done {
		reply(attempt.Reply)
		return true
	}
	ok, err := d.asks.ResolveAnswer(ctx, id, attempt.Ask.ID, attempt.Resolution, action)
	left := d.asks.EndAnswer(id, attempt, err == nil)
	switch {
	case err != nil:
		reply(i18n.T(lang, "assistant-channels_plugin.answer_not_sent", i18n.Args{"error": textfmt.Clip(textfmt.OneLine(err.Error()), 200)}))
	case !ok:
		reply(i18n.T(lang, "assistant-channels_plugin.answered_elsewhere"))
	default:
		reply(channel.Answered(lang, attempt.Resolution))
	}
	if left > 0 {
		reply(i18n.T(lang, "assistant-channels_plugin.more_waiting", i18n.Args{"count": left}))
	}
	return true
}

func (d *Domain) answerLate(ctx context.Context, id string, m channel.Message, text string) bool {
	if !d.asks.TakeLateAnswer(id, text, len(m.Images) == 0 && len(m.Files) == 0) {
		return false
	}
	_ = d.incoming.Tell(ctx, id, m.ID, i18n.T(d.incoming.Language(ctx), "assistant-channels_plugin.answered_elsewhere"), channel.OutNote)
	return true
}

const endedAskFor = 10 * time.Minute

type endedAsk struct {
	ask *channel.Ask
	at  time.Time
}

// AskHistory remembers the latest ask that ended away from a channel. The
// channel book serializes it with the waiting asks.
type AskHistory struct {
	ended map[string]endedAsk
}

func (h *AskHistory) Forget(id string) { delete(h.ended, id) }

func (h *AskHistory) Remember(a *channel.Ask, now time.Time) {
	if h.ended == nil {
		h.ended = make(map[string]endedAsk)
	}
	h.ended[a.Channel] = endedAsk{ask: a, at: now}
}

func (h *AskHistory) TakeLate(id, text string, textOnly bool, now time.Time) bool {
	e, ok := h.ended[id]
	h.Forget(id)
	return ok && now.Sub(e.at) < endedAskFor && textOnly && channel.ReadsAsAnswer(e.ask, text)
}

func (h *AskHistory) DropClosed(asks []*channel.Ask, pending map[string]bool, now func() time.Time) []*channel.Ask {
	return slices.DeleteFunc(asks, func(a *channel.Ask) bool {
		if pending[a.ID] {
			return false
		}
		h.Remember(a, now())
		return true
	})
}

func (h *AskHistory) Read(asks []*channel.Ask, id, text string, lang i18n.Lang) AnswerAttempt {
	var ask *channel.Ask
	for _, a := range asks {
		if a.Channel == id && (!a.Later || channel.ReadsAsAnswer(a, text)) {
			ask = a
		}
	}
	if ask == nil {
		return AnswerAttempt{}
	}
	h.Forget(id)
	// A persisted ask can already be at its final step after a crash before resolve.
	if ask.Kind == proto.IxQuestion && ask.Step == len(ask.Questions) {
		RewindLastAnswer(ask)
	}
	res, done, reply := channel.ReadAnswer(lang, ask, text)
	if done {
		res.Answers = maps.Clone(res.Answers)
	} else if reply == "" {
		reply = channel.QuestionText(lang, ask, ask.Step)
	}
	return AnswerAttempt{Ask: ask, Resolution: res, Done: done, Reply: reply}
}

func (h *AskHistory) Finish(asks []*channel.Ask, id string, answer AnswerAttempt, resolved bool) ([]*channel.Ask, int) {
	ask := answer.Ask
	if resolved {
		asks = slices.DeleteFunc(asks, func(a *channel.Ask) bool { return a.ID == ask.ID })
		if ended, ok := h.ended[id]; ok && ended.ask.ID == ask.ID {
			h.Forget(id)
		}
	} else {
		RewindLastAnswer(ask)
	}
	left := 0
	for _, a := range asks {
		if a.Channel == id && a.ID != ask.ID {
			left++
		}
	}
	return asks, left
}

func RewindLastAnswer(a *channel.Ask) {
	if a.Kind != proto.IxQuestion || a.Step == 0 || a.Step > len(a.Questions) {
		return
	}
	delete(a.Answers, a.Questions[a.Step-1].Question)
	a.Step--
}
