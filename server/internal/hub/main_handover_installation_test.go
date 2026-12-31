package hub

// One evening of an installation: Main goes on in a fresh segment while its Agents report. A real hub, a real manager
// with its database and the scripted computer, which also announces what a current node does and prepares segments.

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harnesscaps"
	"github.com/shannon0321/jarvis/server/internal/node/supervisioninput"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type announcingMirror struct{ *mirrorDevices }

func (d announcingMirror) NodeAnnounced(machine, capability string) bool {
	m := d.h.localMachine(machine)
	return m != nil && m.announces(capability)
}

func TestMainHandoverReachesTheNewSegmentAcrossAnInstallation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const (
			question = "Which region should the export go to first?"
			finished = "The search index is rebuilt and verified."
			fresh    = "segment-private-alice"
		)
		n := newInstallations(t)
		alice := n.add("Alice", "Friday")
		machine, main, c := alice.node.m.cfg.ID, "main-private-alice", alice.computer

		// The computer is a current node's: it takes supervision into a running turn, and hosts the segments.
		alice.node.m.mu.Lock()
		alice.node.m.info.Protocol, alice.node.m.info.Capabilities = 1, []string{nodeproto.RolloverInput, nodeproto.SupervisionMidTurn}
		alice.node.m.mu.Unlock()
		type input struct {
			session, text string
			at            time.Time
		}
		var inputs []input // under c.mu
		alice.node.mu.Lock()
		alice.node.answer = func(method string, p map[string]any) (any, bool) {
			session, _ := p["session_id"].(string)
			switch method {
			case "session.items":
				out, ok := c.answer(method, p)
				items := out.(map[string]any)["items"].([]proto.Item)
				// A switch cuts the stretch at a proven end.
				return map[string]any{"history": "h1", "from_seq": 0, "to_seq": 1, "items": append([]proto.Item{{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Ship the export."}}, items...)}, ok
			case "assistant.segment.check":
				return map[string]any{"registered": true, "engine": "agy|runtime:agy", "prepare": true}, true
			case "assistant.segment.prepare":
				c.mu.Lock()
				defer c.mu.Unlock()
				c.sessions = append(c.sessions, proto.Session{SessionID: fresh, Assistant: true, Agent: "agy", Launcher: "agy",
					SourceInstanceID: "instance", Cwd: convDir, Status: proto.StatusIdle, UpdatedAt: time.Now()})
				return map[string]any{"session_id": fresh, "prepared": true}, true
			case "assistant.segment.retire", "assistant.segment.restore":
				return map[string]bool{"ok": true}, true
			case "assistant.send":
				text, _ := p["text"].(string)
				c.mu.Lock()
				source, _ := p["message_source"].(map[string]any)
				kind, _ := source["kind"].(string)
				mid, _ := p[assistantwire.SupervisionMidTurnParam].(bool)
				ctx := supervisioninput.With(t.Context(), &proto.MessageSource{Kind: kind}, mid)
				for i, row := range c.sessions {
					if row.SessionID != session {
						continue
					}
					if row.Status == proto.StatusWorking && supervisioninput.WaitsForIdle(ctx, harnesscaps.AssistantMidTurn(row.Agent)) {
						c.mu.Unlock()
						return &rpc.Error{Code: assistantwire.CodeConversationBusy}, true
					}
					if session == fresh {
						c.sessions[i].Status = proto.StatusWorking // the first accepted turn stays busy
					}
				}
				inputs = append(inputs, input{session, text, time.Now()})
				c.mu.Unlock()
			}
			return c.answer(method, p)
		}
		alice.node.mu.Unlock()
		alice.tune = func(o *assistant.Options) { o.Devices = announcingMirror{o.Devices.(*mirrorDevices)} }
		alice.stop()
		alice.start()
		to := func(session string) (out []input) {
			c.mu.Lock()
			defer c.mu.Unlock()
			for _, in := range inputs {
				if in.session == session {
					out = append(out, in)
				}
			}
			return out
		}

		endTurn := func(id string) {
			alice.hub.asst().TurnEnded(t.Context(), assistantwire.SessionRef{MachineID: machine, SessionID: id})
			synctest.Wait()
		}

		// Main hands out two tasks early in the evening.
		var agents []string
		alice.turn(main, func() {
			for _, task := range []struct{ title, prompt string }{
				{"Export the report", "Write the export."}, {"Rebuild the index", "Rebuild the search index."},
			} {
				alice.must(main, "task_plan", map[string]any{"tasks": []any{map[string]any{"title": task.title, "prompt": task.prompt,
					"machine": machine, "cwd": "/home/me/private-alice/work", "supervisor": false, "done_when": []string{"it is done"}}}})
				agents = append(agents, n.reads(alice, task.prompt))
			}
		})
		endTurn(main)
		time.Sleep(10 * time.Minute)
		synctest.Wait()

		// Its context is full when its next turn ends: the brief is asked for.
		c.mu.Lock()
		for k := range c.sessions {
			if s := &c.sessions[k]; s.SessionID == main {
				s.Agent, s.Launcher, s.ContextWindow, s.ContextTokens = "agy", "agy", 200_000, 160_000
			}
		}
		c.mu.Unlock()
		before := len(to(main))
		alice.turn(main, func() {})
		endTurn(main)
		asked := func() []input { return to(main)[before:] }
		n.until("the brief is asked for", func() bool {
			return slices.ContainsFunc(asked(), func(in input) bool { return strings.Contains(in.text, "private handoff") })
		})
		start := time.Now()
		at := func(d time.Duration) { time.Sleep(time.Until(start.Add(d))); synctest.Wait() }
		alice.status(main, proto.StatusWorking) // the handoff turn

		at(12 * time.Second)
		alice.must(agents[0], "report_to_supervisor", map[string]any{"kind": "question", "text": question})
		at(66 * time.Second)
		alice.must(main, "session_rollover", map[string]any{"notes": "Check the result."})
		at(80 * time.Second)
		alice.must(agents[1], "report_to_supervisor", map[string]any{"kind": "done", "text": finished,
			"criteria": []any{map[string]any{"number": 1, "state": "met", "evidence": "the index answers"}}})
		c.mu.Lock()
		for k := range c.sessions {
			if s := &c.sessions[k]; s.SessionID == agents[1] {
				s.LastText = finished
			}
		}
		c.mu.Unlock()
		alice.status(agents[1], proto.StatusIdle)
		endTurn(agents[1])
		at(95 * time.Second)
		// Count from the end of the brief, including the time the switch itself takes.
		switched := time.Now()
		alice.status(main, proto.StatusIdle)
		endTurn(main)

		n.until("the switch is recorded", func() bool {
			conv, err := alice.db.LogicalConversation(context.Background(), machine, main)
			if err != nil || conv == nil || conv.Switch == nil && conv.Epoch < 2 {
				return false
			}
			return true
		})
		at(10 * time.Minute)
		synctest.Wait()

		if got := asked(); len(got) != 1 {
			for _, in := range got[1:] {
				t.Errorf("the old segment got, %v after the brief was asked for:\n%s", in.at.Sub(start).Round(time.Second), in.text)
			}
		}
		// What the handoff says of the open tasks is not the message itself.
		for what, words := range map[string]string{"question": question, "finished task": finished} {
			var got []time.Duration
			for _, in := range to(fresh) {
				if strings.Contains(transcript.StripHiddenContext(in.text), words) {
					got = append(got, in.at.Sub(switched))
				}
			}
			t.Logf("%s deliveries to the successor after the brief: %v", what, got)
			if len(got) != 1 || got[0] < 0 || got[0] > 5*time.Second {
				t.Errorf("expected the %s once within five seconds, got %v", what, got)
			}
		}
	})
}
