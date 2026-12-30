package hub

// The computer of an installation of the shared chats' suites, and the turns its scripted assistant takes: the manager
// puts messages into conversations there, and a test takes them one by one and calls the tools as the conversation
// would.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type computer struct {
	mu            sync.Mutex
	name          string
	awaitingReply string    // session whose next room input waits for the scripted native reply
	received      []message // what was put into conversations, oldest first
	opened        []string  // conversations and Agents started, for the computer to list
	listed        int       // of opened, those it has listed
	chats         int
	agentModes    []string        // permission modes received on session.start, in order
	sessions      []proto.Session // what the computer lists, its own truth whatever the hub was told back
}

type message struct {
	session, text, reply string
	delivery             string // the room turn whose answer is still to come
	taken                bool   // a test has read it
}

// take marks the oldest message a test has not read that pick takes, and answers it.
func (c *computer) take(pick func(message) bool) (message, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.received {
		if m := &c.received[k]; !m.taken && pick(*m) {
			m.taken = true
			return *m, true
		}
	}
	return message{}, false
}

// answer takes the computer's part of the manager's and the hub's requests.
func (c *computer) answer(method string, p map[string]any) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch method {
	case "session.items":
		id, _ := p["session_id"].(string)
		var items []proto.Item
		for _, m := range c.received {
			if m.session == id && m.reply != "" {
				items = append(items, proto.Item{Kind: proto.KindText, Role: "user", Text: m.text},
					proto.Item{Kind: proto.KindText, Role: "assistant", Text: m.reply})
			}
		}
		return map[string]any{"items": items}, true
	case "workspace.resolve":
		path, _ := p["path"].(string)
		return proto.Workspace{Cwd: path, Available: true}, true
	case "assistant.send", "session.send":
		session, _ := p["session_id"].(string)
		if session == "" { // a new conversation, under an id of this computer's own
			c.chats++
			session = fmt.Sprintf("chat-private-%s-%d", c.name, c.chats)
			c.opened = append(c.opened, session)
		}
		text, _ := p["text"].(string)
		if text != "" {
			m := message{session: session, text: text, reply: "I checked."}
			if src := prompts.ItemSource(proto.Item{Kind: proto.KindText, Role: "user", Text: text}); src != nil && src.Kind == proto.SourceRoom {
				m.delivery = src.TurnID
				if c.awaitingReply == session {
					m.reply, c.awaitingReply = "", ""
				}
			}
			c.received = append(c.received, m)
		}
		return map[string]any{"session_id": session}, true
	case "session.modes":
		for i := range c.sessions {
			if c.sessions[i].SessionID == p["session_id"] {
				c.sessions[i].PermissionMode = p["permission_mode"].(string)
				return map[string]bool{"ok": true}, true
			}
		}
	case "session.start":
		mode, _ := p["permission_mode"].(string)
		c.agentModes = append(c.agentModes, mode)
		session := fmt.Sprintf("agent-private-%s-%d", c.name, len(c.agentModes))
		c.opened = append(c.opened, session)
		text, _ := p["prompt"].(string)
		c.received = append(c.received, message{session: session, text: text})
		return map[string]any{"session": proto.Session{SessionID: session, Status: proto.StatusWorking}}, true
	}
	return nil, false
}

// list adds what was started since to the sessions the computer lists.
func (i *installation) list() {
	c := i.computer
	c.mu.Lock()
	opened := c.opened[c.listed:]
	c.listed = len(c.opened)
	for _, id := range opened {
		s := proto.Session{SessionID: id, Assistant: strings.HasPrefix(id, "chat-"), SourceInstanceID: "instance", Cwd: convDir,
			Status: proto.StatusIdle, UpdatedAt: time.Now()}
		if !s.Assistant { // an Agent just started is at work
			s.Status, s.Facets = proto.StatusWorking, &proto.SessionFacets{TurnPhase: proto.TurnPhaseExecuting}
		}
		c.sessions = append(c.sessions, s)
		i.private["conversation "+id] = id
	}
	sessions := slices.Clone(c.sessions)
	c.mu.Unlock()
	if len(opened) > 0 {
		i.node.m.setSessions(sessions)
	}
}

// status lists session as at work (running a tool) or idle, and waits for the hub to show it.
func (i *installation) status(session, status string) {
	i.node.m.setSessions(i.listedAs(session, status))
}

// reports is status without that wait, for a chat's turn: the turn waits for the chat to show it instead.
func (i *installation) reports(session, status string) {
	sessions := i.listedAs(session, status)
	machine := i.node.m.cfg.ID
	for k := range sessions {
		sessions[k].MachineID = machine
	}
	d := mirrorOf(i.hub)
	d.mu.Lock()
	d.lists[machine] = slices.Clone(sessions)
	d.mu.Unlock()
	raw, err := json.Marshal(map[string]any{"sessions": sessions})
	if err != nil {
		i.net.t.Fatal(err)
	}
	i.manager.svc.NodeEvent(machine, "sessions.changed", raw)
}

// listedAs is the computer's list with session at status.
func (i *installation) listedAs(session, status string) []proto.Session {
	c := i.computer
	c.mu.Lock()
	for k := range c.sessions {
		if s := &c.sessions[k]; s.SessionID == session {
			s.Status, s.Facets, s.UpdatedAt = status, nil, time.Now()
			if status == proto.StatusWorking {
				s.Facets = &proto.SessionFacets{TurnPhase: proto.TurnPhaseExecuting}
			}
		}
	}
	defer c.mu.Unlock()
	return slices.Clone(c.sessions)
}

// reads waits until a message holding words is put into a conversation of i's computer, and answers which.
func (n *installations) reads(i *installation, words string) (session string) {
	n.t.Helper()
	return n.readsIn(i, "", words).session
}

// readsIn is reads in one conversation of i's computer, or in any with session "".
func (n *installations) readsIn(i *installation, session, words string) (m message) {
	n.t.Helper()
	n.until(i.name+"'s computer is told "+words, func() bool {
		i.list()
		var ok bool
		m, ok = i.computer.take(func(m message) bool {
			return (session == "" || m.session == session) && strings.Contains(m.text, words)
		})
		return ok
	})
	i.counted(m, words)
	return m
}

// counted waits until the manager counts a chat's line or question as brought into its conversation. The computer has
// the words a moment before, and a turn that started in between would not be theirs.
func (i *installation) counted(m message, words string) {
	i.net.t.Helper()
	room := i.roomOf(m.session)
	if room == "" {
		return
	}
	var seq int64
	lines := i.lines(room)
	for _, l := range lines {
		if strings.Contains(lineWords(l, lines), words) {
			seq = max(seq, l.Seq)
		}
	}
	store, ok := roomstore.Of(i.db)
	if !ok {
		i.net.t.Fatal("no store of shared chats")
	}
	// Heard survives a restart that has already published the pending reply.
	// A task result has no matching text on the card, so wait for its own delivery ID.
	ctx := i.net.t.Context()
	i.net.until(i.name+"'s chat has heard "+words, func() bool {
		r, there, err := store.Room(ctx, room)
		if err != nil || !there {
			return false
		}
		if seq != 0 || m.delivery == "" {
			return r.Heard >= seq
		}
		line, found, err := store.Line(ctx, r.Pending)
		return err == nil && found && rooms.DeliveryID(room, line.ID, line.Call) == m.delivery
	})
}

// lineWords are the words a line brings into a conversation: what was said or asked, and for the end of a question,
// the question.
func lineWords(l assistantwire.RoomLineView, lines []assistantwire.RoomLineView) string {
	switch l.Kind {
	case assistantwire.RoomKindSaid:
		var body assistantwire.RoomSaidBody
		_ = json.Unmarshal(l.Body, &body)
		return body.Text
	case assistantwire.RoomKindAsk:
		var body assistantwire.RoomAskBody
		_ = json.Unmarshal(l.Body, &body)
		return body.Question
	case assistantwire.RoomKindEvent:
		var body assistantwire.RoomEventBody
		if _ = json.Unmarshal(l.Body, &body); body.What == assistantwire.RoomAskClosed {
			if k := slices.IndexFunc(lines, func(q assistantwire.RoomLineView) bool { return q.ID == body.Ask }); k >= 0 {
				return lineWords(lines[k], lines)
			}
		}
	}
	return ""
}

// chat is the conversation of i's assistant in the chat, as its row names it once the manager has opened it, with
// no greeting input.
func (n *installations) chat(i *installation, room string) (session string) {
	n.t.Helper()
	n.until(i.name+"'s assistant is in the chat", func() bool {
		i.list()
		row, ok := i.row(room)
		if ok && row.Session != nil {
			session = row.Session.SessionID
		}
		return session != ""
	})
	i.list()
	return session
}

// turn runs act as a turn of session. The manager hears of it as it does of any turn on a computer: from the list,
// which shows the conversation at work and then idle. For a chat's conversation it waits until the chat shows it, and
// after it until the chat shows nothing, or that its assistant asks its owner.
func (i *installation) turn(session string, act func()) {
	i.net.t.Helper()
	i.list()
	room := i.roomOf(session)
	say := i.status
	if room != "" {
		say = i.reports
	}
	say(session, proto.StatusWorking)
	var call string
	if room != "" {
		st, _ := roomstore.Of(i.db)
		chat, _, _ := st.Room(i.net.t.Context(), room)
		call = chat.Pending
		if call != "" {
			i.net.until(i.name+" sees the call in progress", func() bool {
				if i.atWork(room) {
					return true
				}
				say(session, proto.StatusWorking)
				return false
			})
		}
	}
	act()
	say(session, proto.StatusIdle)
	if room != "" {
		// A computer lists its sessions with every change, and its last word is "idle". A list that showed the turn at work
		// may be worked off after the turn's end, so it says so again, every half second, while the chat still shows work.
		st, _ := roomstore.Of(i.db)
		listed := time.Now()
		i.net.until(i.name+"'s chat shows its turn over", func() bool {
			row, _ := i.row(room)
			// A private decision card may appear before the public reply is collected.
			// Finish this call before starting the next scripted turn in the same session.
			chat, found, err := st.Room(i.net.t.Context(), room)
			if err == nil && found && (call == "" || chat.Pending != call) && (!i.atWork(room) || i.does(room, row.Me, assistantwire.RoomAsking)) {
				return true
			}
			if time.Since(listed) > 500*time.Millisecond {
				say(session, proto.StatusIdle)
				listed = time.Now()
			}
			return false
		})
	}
}

// roomOf is the chat whose conversation session is, "" for none.
func (i *installation) roomOf(session string) string {
	i.net.t.Helper()
	for _, row := range i.rows() {
		if row.Session != nil && row.Session.SessionID == session {
			return row.ID
		}
	}
	return ""
}

// atWork reports that the chat shows i's own assistant at something.
func (i *installation) atWork(room string) bool {
	i.net.t.Helper()
	row, _ := i.row(room)
	return slices.ContainsFunc(row.Now, func(n assistantwire.RoomNow) bool { return n.Side == row.Me })
}

// tool calls one of the manager's tools as session, and answers what it said and whether it failed.
func (i *installation) tool(session, name string, args any) (string, bool) {
	t := i.net.t
	t.Helper()
	raw, err := json.Marshal(map[string]any{"name": name, "args": args, "session_id": session, "assistant": strings.HasPrefix(session, "chat-") || strings.HasPrefix(session, "main-")})
	if err != nil {
		t.Fatal(err)
	}
	res, handled, err := i.manager.svc.NodeRequest(context.Background(), i.node.m.cfg.ID, "mcp.call", raw)
	out, ok := res.(proto.ToolResult)
	if err != nil || !handled || !ok {
		t.Fatalf("%s: %s: %v %v %T", i.name, name, handled, err, res)
	}
	return textOf(out), out.IsError
}

// must is a tool that must succeed.
func (i *installation) must(session, name string, args any) string {
	i.net.t.Helper()
	out, failed := i.tool(session, name, args)
	if failed {
		i.net.t.Fatalf("%s: %s: %s", i.name, name, out)
	}
	return out
}

// tell is the owner's private message to one of their conversations.
func (i *installation) tell(session, text string) {
	i.net.t.Helper()
	i.private["words in private: "+text] = text
	i.ok(nil, http.MethodPost, "/api/v1/sessions/"+i.node.m.cfg.ID+"/"+session+"/messages", map[string]any{"text": text})
}

// awaitReply leaves the next room input without a final answer until the
// script supplies one. Arm it before delivery can trigger an idle read.
func (i *installation) awaitReply(session string) {
	c := i.computer
	c.mu.Lock()
	c.awaitingReply = session
	c.mu.Unlock()
}

// reply leaves the native final text on the exact input the manager delivered.
func (i *installation) reply(session, text string) {
	c := i.computer
	c.mu.Lock()
	defer c.mu.Unlock()
	// A private follow-up can arrive after take and before this turn ends.
	for k, m := range slices.Backward(c.received) {
		if m.session == session && m.taken {
			c.received[k].reply = text
			return
		}
	}
	i.net.t.Fatal("missing call")
}
