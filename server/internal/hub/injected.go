package hub

import (
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// withInjected marks, on items going to the apps, the user lines Persona wrote for the model (a task's notice, a
// scheduled run, a wake-up…): the apps show one line, not a bubble with the model's instructions in it (docs/protocol/
// protocol.md "Messages injected by Persona"). Historical notices can link by an unambiguous title.
func (h *Hub) withInjected(items []proto.Item) []proto.Item {
	for i := range items {
		it := &items[i]
		if in := prompts.DisplayInjection(*it); in != nil {
			if it.Injected == nil {
				if in.Kind == proto.InjectedTaskNotice && in.TodoID == "" {
					in.TodoID = h.taskByTitle(in.Title)
				}
				in.Line = prompts.InjectedLine(h.userLang(), in)
			}
			it.Injected = in
		}
		if it.Receipt != nil {
			if it.Receipt.Handoff != nil {
				it.Receipt = &proto.TranscriptReceipt{Handoff: it.Receipt.Handoff}
			} else {
				it.Receipt = nil
			}
		}
		it.Source = prompts.ItemSource(*it)
	}
	return items
}

// withInjectedIn is withInjected plus the turn stamps of session sid (transcript.WithTurnStamps, SessionView.TurnStamps).
func (h *Hub) withInjectedIn(sid string, items []proto.Item) []proto.Item {
	_, v := h.conversation(sid)
	return transcript.WithTurnStamps(h.withInjected(items), v.TurnStamps)
}

// taskByTitle is the open task (a todo an assistant conversation opened) titled title; "" when none or several.
func (h *Hub) taskByTitle(title string) string {
	tl := &h.todoLinks
	tl.mu.RLock()
	defer tl.mu.RUnlock()
	id := ""
	for _, l := range tl.links {
		if !l.Task || l.Title != title {
			continue
		}
		if id != "" && id != l.TodoID {
			return ""
		}
		id = l.TodoID
	}
	return id
}
