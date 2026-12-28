package hub

// The computer of an installation of the two-installation suite, and the turns its scripted assistant takes: the
// manager puts messages into conversations there, and a test reads them and calls the tools as the conversation would.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type computer struct {
	mu       sync.Mutex
	name     string
	received []message // what was put into conversations, oldest first
	read     int       // the messages a test has taken
	opened   []string  // conversations and Agents started, for the computer to list
	listed   int       // of opened, those it has listed
	chats    int
	agents   int
	sessions []proto.Session // what the computer lists, its own truth whatever the hub was told back
}

type message struct{ session, text string }

// answer takes the computer's part of the manager's and the hub's requests.
func (c *computer) answer(method string, p map[string]any) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch method {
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
		c.received = append(c.received, message{session, text})
		return map[string]any{"session_id": session}, true
	case "session.start":
		c.agents++
		session := fmt.Sprintf("agent-private-%s-%d", c.name, c.agents)
		c.opened = append(c.opened, session)
		text, _ := p["prompt"].(string)
		c.received = append(c.received, message{session, text})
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

// status lists session as at work (running a tool) or idle.
func (i *installation) status(session, status string) {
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
	sessions := slices.Clone(c.sessions)
	c.mu.Unlock()
	i.node.m.setSessions(sessions)
}

// reads waits until a message holding words is put into a conversation of i's computer, and answers which.
func (n *installations) reads(i *installation, words string) (session string) {
	n.t.Helper()
	n.until(i.name+"'s computer is told "+words, func() bool {
		i.list()
		i.computer.mu.Lock()
		defer i.computer.mu.Unlock()
		for i.computer.read < len(i.computer.received) {
			m := i.computer.received[i.computer.read]
			i.computer.read++
			if strings.Contains(m.text, words) {
				session = m.session
				return true
			}
		}
		return false
	})
	i.counted(session, words)
	return session
}

// counted waits until the manager counts a chat's line as brought into its conversation. The computer has the words a
// moment before, and a turn that started in between would not be theirs.
func (i *installation) counted(session, words string) {
	i.net.t.Helper()
	room := i.roomOf(session)
	if room == "" {
		return
	}
	var seq int64
	for _, l := range i.lines(room) {
		if l.Kind == assistantwire.RoomKindSaid && strings.Contains(string(l.Body), words) {
			seq = max(seq, l.Seq)
		}
	}
	rooms, ok := roomstore.Of(i.db)
	if !ok {
		i.net.t.Fatal("no store of shared chats")
	}
	i.net.until(i.name+"'s chat has heard "+words, func() bool {
		r, there, err := rooms.Room(context.Background(), room)
		return err == nil && there && r.Heard >= seq
	})
}

// chat is the conversation of i's assistant in the chat, as its row names it once the manager has opened it, with
// its opening turn taken.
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
	n.reads(i, "You are "+i.assistant)
	i.turn(session, func() {})
	return session
}

// turn runs act as a turn of session. The manager hears of it as it does of any turn on a computer: from the list,
// which shows the conversation at work and then idle. For a chat's conversation it waits until the chat shows it, and
// after it until the chat shows nothing, or that its assistant asks its owner.
func (i *installation) turn(session string, act func()) {
	i.net.t.Helper()
	i.list()
	room := i.roomOf(session)
	i.status(session, proto.StatusWorking)
	if room != "" {
		// A computer reports its list again and again. A turn's end is handled on its own, after the list that showed it,
		// and may clear the word of the turn that began meanwhile until the next report.
		i.net.until(i.name+"'s chat shows its turn", func() bool {
			if i.atWork(room) {
				return true
			}
			i.status(session, proto.StatusWorking)
			return false
		})
	}
	act()
	i.status(session, proto.StatusIdle)
	if room != "" {
		// A computer lists its sessions with every change, and its last word is "idle". A list that showed the turn at work
		// may be worked off after the turn's end, so it says so again, every half second, while the chat still shows work.
		listed := time.Now()
		i.net.until(i.name+"'s chat shows its turn over", func() bool {
			row, _ := i.row(room)
			if !i.atWork(room) || i.does(room, row.Me, assistantwire.RoomAsking) {
				return true
			}
			if time.Since(listed) > 500*time.Millisecond {
				i.status(session, proto.StatusIdle)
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
