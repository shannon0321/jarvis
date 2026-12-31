package assistant

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/node/supervisioninput"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Main hands over while its workers report: the scripted computer runs turns, so it refuses what may not wait for one
// and takes a supervision message into a running turn.

const handoverMain = "main-chat"

type handoverNodes struct{ *fleetDevs }

func (handoverNodes) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.RolloverInput || capability == nodeproto.SupervisionMidTurn
}

type handoverInput struct {
	session, text string
	brief         bool
	at            time.Time
}

type handover struct {
	t     *testing.T
	s     *Service
	f     *fakeHub
	nodes handoverNodes
	store *managerstore.Store

	mu          sync.Mutex
	working     bool
	workers     []string
	said        map[string]string // the last reply of a worker whose turn ended
	got         []handoverInput
	refuseBrief bool
}

func newHandover(t *testing.T) *handover {
	t.Helper()
	store, f := todoTestDB(t), newFakeHub().withMachine()
	f.ownModels, f.known[handoverMain] = true, true // no model server: its socket would stop the fake clock
	s := withSettings(t, f, New(Options{Hub: f, Store: func() Store { return store }, Logf: testLogf(t)}))
	setSettings(t, s, func(v *Settings) { v.Main = handoverMain })
	h := &handover{t: t, s: s, f: f, store: store, nodes: handoverNodes{newFleetDevs()}}
	h.nodes.add("server", "server").call = func(method string, params json.RawMessage) (any, error) {
		return f.DeviceCall(t.Context(), DeviceCall{Device: "server", Method: method, Params: params})
	}
	s.devs = h.nodes
	setSettings(t, s, func(v *Settings) { v.MainCompactWindow = proto.Int(900_000) })
	stopHolds(t, s)
	h.listed()
	history := &historyRuntime{history: "h1", items: []proto.Item{{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Ship the export."}}}
	f.answerNode(DeviceSessionItems, history.page)
	f.answerNode(DeviceAssistantSend, h.send)
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return segmentTarget{Registered: true, Engine: "agy|runtime:agy", Prepare: true}, nil
	})
	f.answerNode("assistant.segment.prepare", func(string, json.RawMessage) (any, error) {
		return map[string]any{"session_id": "fresh", "prepared": true}, nil
	})
	for _, method := range []string{"assistant.segment.retire", "assistant.segment.restore"} {
		f.answerNode(method, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
	}
	return h
}

// send is the computer's assistant.send.
func (h *handover) send(_ string, raw json.RawMessage) (any, error) {
	var p struct {
		Session string               `json:"session_id"`
		Text    string               `json:"text"`
		Source  *proto.MessageSource `json:"message_source"`
		MidTurn bool                 `json:"supervision_mid_turn"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	busy := &rpc.Error{Code: assistantwire.CodeConversationBusy, Data: json.RawMessage(`{"delivered":"none"}`)}
	h.mu.Lock()
	defer h.mu.Unlock()
	brief := p.Source.IsRollover()
	if brief && h.refuseBrief {
		return nil, busy
	}
	if p.Session == handoverMain {
		input := supervisioninput.With(h.t.Context(), p.Source, p.MidTurn)
		if h.working && supervisioninput.WaitsForIdle(input, true) {
			return nil, busy
		}
		h.working = true
	}
	h.got = append(h.got, handoverInput{p.Session, p.Text, brief, time.Now()})
	return map[string]any{"ok": true}, nil
}

func (h *handover) rows() []proto.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	main := proto.Session{SessionID: handoverMain, Assistant: true, Status: proto.StatusIdle, Agent: "agy", Launcher: "agy",
		Cwd: "/home/me/.persona/assistant", ContextWindow: 1_048_576, ContextTokens: 700_231}
	if h.working {
		main.Status = proto.StatusWorking
	}
	rows := []proto.Session{main}
	for _, id := range h.workers {
		row := proto.Session{SessionID: id, Agent: "codex", Cwd: "/code/app", Status: proto.StatusWorking, State: proto.StateWorking}
		if said, ended := h.said[id]; ended {
			row.Status, row.State, row.LastText = proto.StatusIdle, proto.StateIdle, said
		}
		rows = append(rows, row)
	}
	return rows
}

func (h *handover) listed() {
	h.nodes.setSessions("server", h.rows())
	h.f.setSessions("server", h.rows()...)
}

func (h *handover) turn(working bool) {
	h.mu.Lock()
	h.working = working
	h.mu.Unlock()
	h.listed()
}

// turnEnds is what the manager does when Main's turn ends: the list drains the relay queue at once, and the rollover
// looks after the turn has settled.
func (h *handover) turnEnds() {
	h.turn(false)
	h.s.drainRelays("server", h.rows())
	time.Sleep(600 * time.Millisecond)
	synctest.Wait()
	h.s.rollover.OnTurnEnded(h.t.Context(), "server", handoverMain)
	synctest.Wait()
}

// worker puts an Agent on a new to-do that Main supervises.
func (h *handover) worker(title, session string) string {
	h.t.Helper()
	ctx := h.t.Context()
	todo, err := h.s.createTodo(ctx, title, "", handoverMain, "")
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.s.superviseTodo(ctx, todo.ID, handoverMain, nil, 0); err != nil {
		h.t.Fatal(err)
	}
	h.mu.Lock()
	h.workers = append(h.workers, session)
	h.mu.Unlock()
	h.listed()
	if err := h.s.linkTodoAgentWithSource(ctx, todo.ID, "server", session, "Builder", "/code/app", "codex", "", "manual", ""); err != nil {
		h.t.Fatal(err)
	}
	h.s.taskWorking(ctx, "server", session) // its first turn runs
	time.Sleep(time.Second)
	return todo.ID
}

func (h *handover) report(session, kind, text string) {
	h.t.Helper()
	args, _ := json.Marshal(map[string]string{"kind": kind, "text": text})
	if res := h.s.agentTool(h.t.Context(), "server", session, "report_to_supervisor", args); res.IsError {
		h.t.Fatal(resultText(res))
	}
}

// finishes is a worker's done report and the end of its turn, whose last reply says the same.
func (h *handover) finishes(session, text string) {
	h.t.Helper()
	h.report(session, "done", text)
	h.mu.Lock()
	h.said = map[string]string{session: text}
	h.mu.Unlock()
	h.listed()
	h.s.taskTurnEnded(h.t.Context(), "server", session)
	synctest.Wait()
}

// wait lets d pass, with the switch worked on every second as the manager's loop does.
func (h *handover) wait(d time.Duration) {
	for range int(d / time.Second) {
		time.Sleep(time.Second)
		h.s.logicalSweep(h.t.Context())
		synctest.Wait()
	}
}

func (h *handover) askBrief() {
	h.t.Helper()
	h.s.rollover.OnTurnEnded(h.t.Context(), "server", handoverMain)
	synctest.Wait()
	if got := h.inputs(handoverMain); len(got) != 1 || !got[0].brief {
		h.t.Fatalf("brief request: %+v", got)
	}
	h.listed()
}

func (h *handover) saveBrief() {
	h.t.Helper()
	if _, err := h.s.rollover.RequestRollover(h.t.Context(), "server", handoverMain, rollover.Request{HandoffBrief: rollover.HandoffBrief{Notes: "Check the result."}}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *handover) inputs(session string) (out []handoverInput) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, in := range h.got {
		if in.session == session {
			out = append(out, in)
		}
	}
	return out
}

// arrived counts the inputs of session that bring words, leaving out what a handoff says of them.
func (h *handover) arrived(session, words string) (n int, last time.Time) {
	for _, in := range h.inputs(session) {
		if strings.Contains(transcript.StripHiddenContext(in.text), words) {
			n, last = n+1, in.at
		}
	}
	return n, last
}

func (h *handover) once(session, words string, by time.Time) {
	h.t.Helper()
	if n, at := h.arrived(session, words); n != 1 || at.After(by) {
		h.t.Errorf("%q reached %s %d time(s), last %v after the deadline", words, session, n, at.Sub(by))
	}
}

func (h *handover) oldGotOnlyTheBrief() {
	h.t.Helper()
	for _, in := range h.inputs(handoverMain) {
		if !in.brief {
			h.t.Errorf("the old segment got, besides the brief request:\n%s", in.text)
		}
	}
}

const (
	askedRegion   = "Which region should the export go to?"
	finishedIndex = "The search index is rebuilt and verified."
)

// switches ends the handoff turn and answers when the switch was recorded.
func (h *handover) switches() time.Time {
	h.t.Helper()
	h.turnEnds()
	c, err := h.store.LogicalConversation(h.t.Context(), "server", handoverMain)
	if err != nil || c == nil || c.Switch == nil && c.Epoch < 2 {
		h.t.Fatalf("no switch recorded: %+v, %v", c, err)
	}
	return time.Now()
}

func TestRacingDigestSurvivesBusySuccessor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		h.askBrief()
		h.saveBrief()
		h.switches()
		defer func() { time.Sleep(time.Second); synctest.Wait() }() // settle the history writer
		ctx := t.Context()
		load := func() *managerstore.LogicalConversation {
			c, err := h.store.LogicalConversation(ctx, "server", handoverMain)
			if err != nil || c == nil {
				t.Fatalf("logical Main: %v", err)
			}
			return c
		}
		var received []string
		refusal := ""
		h.f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
			var p struct {
				ID   string `json:"once_id"`
				Text string
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			if refusal != "" {
				return nil, &rpc.Error{Code: refusal, Data: json.RawMessage(`{"delivered":"none"}`)}
			}
			if !strings.HasSuffix(p.Text, p.ID) {
				t.Fatalf("lost digest %q: %q", p.ID, p.Text)
			}
			received = append(received, p.ID)
			return map[string]bool{"ok": true}, nil
		})
		// An existing claim holds later relay work. A second digest can
		// already be queued if both admissions observed an empty queue.
		for _, id := range []string{"question", "review"} {
			if id == "review" {
				digest := supervision.WithRunTargets(ctx, supervision.Targets{"todo": {sigWorkerStopped}})
				err := h.s.call(digest, "server", DeviceAssistantSend, map[string]any{"session_id": handoverMain, "once_id": "held", "text": "held"}, nil)
				if code, _ := relayErrCode(err); code != assistantwire.CodeConversationBusy || !sendNotTaken(err) {
					t.Fatalf("pending input failed to hold relay: %v", err)
				}
			}
			err := h.s.call(ctx, "server", DeviceAssistantSend, map[string]any{"session_id": handoverMain, "once_id": id,
				"text": id, "message_source": &proto.MessageSource{Kind: proto.SourceSupervision, TurnID: id}}, nil)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := h.s.advanceLogicalConversation(ctx, h.store, load()); err != nil {
			t.Fatal(err)
		}
		c := load()
		if c.Switch != nil || len(received) != 1 {
			t.Fatalf("first delivery: %v, switch=%+v", received, c.Switch)
		}
		for _, code := range []string{assistantwire.CodeConversationBusy, proto.CodeInteractionPending, "compacting", "adapter_busy"} {
			refusal = code
			if err := h.s.drainLogicalInput(ctx, h.store, c); err != nil {
				t.Fatal(err)
			}
			if pending, err := h.store.ConversationInputPending(ctx, "server", handoverMain); err != nil || !pending {
				t.Fatalf("%s lost the second digest: pending=%v err=%v", code, pending, err)
			}
		}
		refusal = ""
		for range 2 {
			if err := h.s.drainLogicalInput(ctx, h.store, load()); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Join(received, ",") != "question,review" {
			t.Fatalf("successor received %v", received)
		}
	})
}

func TestHandoverHoldsWorkersReportsForTheNewSegment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		h.worker("Export the report", "coding-agent")
		h.worker("Rebuild the index", "second-agent")
		h.askBrief()
		start := time.Now()
		h.wait(12 * time.Second)
		h.report("coding-agent", "question", askedRegion)
		h.wait(54 * time.Second)
		h.saveBrief()
		h.wait(14 * time.Second)
		h.finishes("second-agent", finishedIndex)
		h.wait(time.Until(start.Add(95 * time.Second)))
		switched := h.switches()
		h.wait(20 * time.Second)
		h.oldGotOnlyTheBrief()
		h.once("fresh", askedRegion, switched.Add(5*time.Second))
		h.once("fresh", finishedIndex, switched.Add(5*time.Second))
	})
}

func TestHandoverStartsTheNewSegmentForAQuestionAlreadyHeard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		h.worker("Export the report", "coding-agent")
		h.report("coding-agent", "question", askedRegion)
		h.wait(30 * time.Second)
		if n, _ := h.arrived(handoverMain, askedRegion); n != 1 {
			t.Fatalf("the question was not heard before the handoff: %d", n)
		}
		h.turn(false)
		h.mu.Lock()
		h.got = nil
		h.mu.Unlock()
		h.askBrief()
		h.saveBrief()
		h.wait(10 * time.Second)
		// A rate-limited message cannot start the successor while the question waits.
		h.s.queueRelay(handoverMain, relayMsg{Tool: "conversation_send", From: "side-chat", Text: "Later.", At: time.Now(), Due: time.Now().Add(time.Hour)})
		switched := h.switches()
		h.wait(20 * time.Second)
		got := h.inputs("fresh")
		if len(got) != 1 || got[0].brief || got[0].at.After(switched.Add(5*time.Second)) {
			t.Fatalf("the new segment did not start by itself at once: %d input(s)", len(got))
		}
		question, title := strings.Index(got[0].text, "open question: "+askedRegion), strings.Index(got[0].text, "title: Export the report")
		if question < 0 || title < question {
			t.Errorf("the handoff does not list the question first:\n%s", got[0].text)
		}
		if strings.Count(got[0].text, prompts.RenderSessionRolloverResume()) != 1 {
			t.Errorf("the first input does not say why the segment started:\n%s", got[0].text)
		}
	})
}

func TestHandoverOwingNothingStartsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		h.askBrief()
		due := time.Now()
		held := func(id string) bool {
			return h.s.runHold(nil, schedule.Task{SessionID: id}, due, time.Now()) > 0
		}
		if !held(handoverMain) || held("other") {
			t.Error("only the scheduled input to Main must wait")
		}
		h.saveBrief()
		h.wait(10 * time.Second)
		h.turn(false)
		ref := conditions.Ref{Machine: "server", Session: handoverMain}
		if ready, err := (conditionHost{h.s}).WakeReady(t.Context(), ref, false); ready || err != conditions.ErrTargetBusy {
			t.Errorf("a watch could start the outgoing session: %t, %v", ready, err)
		}
		h.switches()
		h.wait(30 * time.Second)
		if held(handoverMain) {
			t.Error("the run stayed held after the switch")
		}
		if got := h.inputs("fresh"); len(got) != 0 {
			t.Fatalf("a conversation that owes nothing was started: %s", got[0].text)
		}
	})
}

func TestHandoverThatFailsGivesTheOldConversationWhatWaited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		h.worker("Export the report", "coding-agent")
		h.askBrief()
		h.wait(12 * time.Second)
		h.report("coding-agent", "question", askedRegion)
		h.wait(20 * time.Second)
		h.saveBrief()
		h.wait(10 * time.Second)
		if n, _ := h.arrived(handoverMain, askedRegion); n != 0 {
			t.Errorf("the question went into the handoff turn")
		}
		h.f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
			return nil, &rpc.Error{Code: "internal", Message: "the computer cannot prepare a segment"}
		})
		h.turnEnds()
		failed := time.Now()
		if h.s.rollover.State().LastCutoverError == "" {
			t.Fatal("the cutover did not fail")
		}
		h.wait(20 * time.Second)
		h.once(handoverMain, askedRegion, failed.Add(5*time.Second))
	})
}

func TestHandoverRefusedItsBriefGivesTheOldConversationWhatWaited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		h.worker("Export the report", "coding-agent")
		var refused time.Time
		h.refuseBrief = true
		h.f.beforeAssistantSend = func() { // runs while the brief request is on its way
			// The owner's turn won: it runs while the request is on its way.
			h.turn(true)
			h.report("coding-agent", "question", askedRegion)
			time.Sleep(10 * time.Second)
			if n, _ := h.arrived(handoverMain, askedRegion); n != 0 {
				t.Errorf("the question went in while the brief was being asked for")
			}
			refused = time.Now()
		}
		h.s.rollover.OnTurnEnded(t.Context(), "server", handoverMain)
		h.wait(20 * time.Second)
		h.once(handoverMain, askedRegion, refused.Add(5*time.Second))
	})
}

func TestHandoverWhoseTurnNeverEndsGivesUpAfterThreeMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		h.worker("Export the report", "coding-agent")
		h.askBrief()
		asked := time.Now()
		h.wait(12 * time.Second)
		h.report("coding-agent", "question", askedRegion)
		h.wait(4 * time.Minute)
		n, at := h.arrived(handoverMain, askedRegion)
		if n != 1 || at.Before(asked.Add(3*time.Minute-time.Second)) || at.After(asked.Add(3*time.Minute+5*time.Second)) {
			t.Fatalf("the held question reached the running turn %d time(s), %v after the brief was asked for", n, at.Sub(asked))
		}
	})
}

func TestHandoverLetsTheOwnerIn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		ctx := t.Context()
		h.askBrief()
		typed := "Stop the export."
		if err := h.s.call(ctx, "server", DeviceAssistantSend, map[string]any{"session_id": handoverMain, "once_id": "typed", "text": typed}, nil); err != nil {
			t.Fatal(err)
		}
		h.once(handoverMain, typed, time.Now())
		h.turn(false) // the turn has ended, the rollover has not looked yet
		if err := h.s.relayToAsker(ctx, askTodo{TodoID: "todo_card", MachineID: "server", SessionID: handoverMain}, "Question", "Use the blue one.", true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		h.once(handoverMain, "Use the blue one.", time.Now())
	})
}

func TestHandoverHoldsAnotherConversationsMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		h.askBrief()
		h.wait(5 * time.Second)
		const note = "The other review is ready."
		if _, err := h.s.sendConversation(t.Context(), "side-chat", handoverMain, note); err != nil {
			t.Fatal(err)
		}
		h.saveBrief()
		h.wait(10 * time.Second)
		switched := h.switches()
		h.wait(40 * time.Second)
		h.oldGotOnlyTheBrief()
		h.once("fresh", note, switched.Add(5*time.Second))
	})
}
