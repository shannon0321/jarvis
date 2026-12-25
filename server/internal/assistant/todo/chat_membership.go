package todo

import (
	"sort"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// botmuxSeen is what a machine's last list said of its botmux sessions: each one's Feishu chat (the online ones) and
// the topics each one dispatched, by the topic's root message; at, when the list came.
type botmuxSeen struct {
	chats      map[string]string // session id -> chat
	dispatched map[string]string // topic root -> the session that dispatched it
	at         time.Time
}

// botmuxChatStale: a machine whose last list is older votes no more in its chats. The assistant is not told a machine
// went away; one with live agents sends a list every 10 s at least (its sessions' updated_at, listKey).
const botmuxChatStale = 10 * time.Minute

// ObserveBotmux keeps machine's botmux sessions from its list (b.mu held). Offline ones dispatch still: a child follows
// its parent's todo while the parent is parked.
func (w Edit) ObserveBotmux(machine string, sessions []proto.Session, now time.Time) {
	seen := botmuxSeen{chats: map[string]string{}, dispatched: map[string]string{}, at: now}
	for _, c := range sessions {
		if c.Chat != "" && c.Status != proto.StatusOffline && c.Status != proto.StatusUnknown {
			seen.chats[c.SessionID] = c.Chat
		}
		for _, topic := range c.Dispatched {
			seen.dispatched[topic] = c.SessionID
		}
	}
	if w.book.botmux == nil {
		w.book.botmux = map[string]botmuxSeen{}
	}
	if len(seen.chats) == 0 && len(seen.dispatched) == 0 {
		delete(w.book.botmux, machine)
		return
	}
	w.book.botmux[machine] = seen
}

// Dispatcher returns the session that dispatched topic, of the first machine by id that knows it (b.mu held).
func (q Inventory) Dispatcher(topic string) ([2]string, bool) {
	machines := make([]string, 0, len(q.book.botmux))
	for machine := range q.book.botmux {
		machines = append(machines, machine)
	}
	sort.Strings(machines)
	for _, machine := range machines {
		if sid, ok := q.book.botmux[machine].dispatched[topic]; ok {
			return [2]string{machine, sid}, true
		}
	}
	return [2]string{}, false
}

// ChatOwners lists, by chat, the open todo each online botmux agent there works for (b.mu held): not those it took by
// this rule (they would vote for themselves, and a todo would spread through a chat from one agent), nor those of a
// machine not heard from lately.
func (q Inventory) ChatOwners(now time.Time) map[string]map[[2]string]string {
	out := map[string]map[[2]string]string{}
	for machine, seen := range q.book.botmux {
		if now.Sub(seen.at) > botmuxChatStale {
			continue
		}
		for sid, chat := range seen.chats {
			key := [2]string{machine, sid}
			if id := q.book.activeBySession[key]; id != "" && !q.assignedByChat(id, key) {
				if out[chat] == nil {
					out[chat] = map[[2]string]string{}
				}
				out[chat][key] = id
			}
		}
	}
	return out
}

// byChat: the agent works for todo id because of its chat (source "chat") (b.mu held).
func (q Inventory) assignedByChat(id string, key [2]string) bool {
	if t := q.book.todos[id]; t != nil {
		for _, a := range t.Agents {
			if a.MachineID == key[0] && a.SessionID == key[1] && a.ReleasedAt == nil && a.DismissedAt == nil {
				return a.Source == "chat"
			}
		}
	}
	return false
}
