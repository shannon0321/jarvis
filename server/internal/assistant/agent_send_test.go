package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// secretary is an agent the main conversation did not hand out (a long-lived one the user opened), working on no todo.
func secretary(f *fakeHub) {
	f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Cwd: "/code/desk", Agent: "claude", Title: "秘书",
		Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: time.Now()})
}

func TestAgentSendReceiptNamesTheAgentAndTheInputThroughMCP(t *testing.T) {
	s, f := newQuietService(t)
	d := profileToolsDevices(s)
	d.setSessions("server", []proto.Session{{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle}})
	d.add("box", "Box")
	first, second := boxAgent("worker-first"), boxAgent("worker-second")
	first.Title, second.Title = "Same title", "Same title"
	d.setSessions("box", []proto.Session{first, second})
	seen := map[string]proto.WorkReceipt{}
	for _, c := range []proto.Session{first, second} {
		res := profileMCPCall(t, s, "conv1", "agent_send", map[string]any{
			"session_id": c.SessionID, "text": "Check " + c.SessionID,
		}, true, false)
		r := workReceipt(t, "agent_send", res)
		if r.MachineID != "box" || r.SessionID != c.SessionID {
			t.Fatalf("receipt %+v did not address the Agent %s", r, c.SessionID)
		}
		assertSendReceipt(t, res, "delivered")
		seen[c.SessionID] = r
	}
	sent := sessionSendCalls(f)
	if len(sent) != 2 || seen[first.SessionID].InputID == seen[second.SessionID].InputID {
		t.Fatalf("Agents of one title were taken for one: receipts=%+v, sends=%d", seen, len(sent))
	}
	for _, call := range sent {
		sid, _ := call["session_id"].(string)
		if got := seen[sid].InputID; got == "" || got != call["client_msg_id"] {
			t.Fatalf("session %q receipt input %q != sent input %v", sid, got, call["client_msg_id"])
		}
	}
	refused := profileMCPCall(t, s, "conv1", "agent_send", map[string]any{"session_id": "missing", "text": "No target"}, true, false)
	r := workReceipt(t, "agent_send", refused)
	if !refused.IsError || r.Reason == "" || r.MachineID != "" || r.SessionID != "" || r.InputID != "" || r.Delivery != "" || sessionSends(f) != 2 {
		t.Fatalf("refused call acquired dispatch evidence: %+v", refused)
	}
}

func TestAgentSendProjectsTheResolvedCrossMachineTarget(t *testing.T) {
	s, f := newQuietService(t)
	d := profileToolsDevices(s)
	d.setSessions("server", []proto.Session{{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle}})
	d.add("review-box", "Review workstation")
	peer := boxAgent("codex-report-review")
	peer.MachineID, peer.Title = "review-box", "Report reviewer"
	d.setSessions(peer.MachineID, []proto.Session{peer})
	f.setSessions(peer.MachineID, peer)
	for _, address := range []string{peer.SessionID, "codex-report", peer.MachineID + "/" + peer.SessionID} {
		t.Run(address, func(t *testing.T) {
			for _, wrapper := range []bool{false, true} {
				args := map[string]any{"session_id": address, "text": "Check the sample report."}
				result := profileMCPCall(t, s, "conv1", "agent_send", args, true, false)
				receipt := workReceipt(t, "agent_send", result)
				sent := sessionSendCalls(f)
				if result.IsError || receipt.MachineID != peer.MachineID || receipt.SessionID != peer.SessionID || receipt.SessionTitle != peer.Title ||
					len(sent) == 0 || sent[len(sent)-1]["client_msg_id"] != receipt.InputID || sent[len(sent)-1]["session_id"] != peer.SessionID {
					t.Fatalf("target delivery: %+v, %+v", receipt, sent)
				}
				name := "agent_send"
				if wrapper {
					name, args = "persona_call", map[string]any{"name": name, "arguments": args}
				}
				native := map[string]any{"content": result.Content, "structuredContent": result.StructuredContent}
				line := fmt.Sprintf(`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"review-call","server":"persona","tool":%q,"arguments":%s,"status":"completed","result":%s}}}`,
					name, mustMarshalJSON(t, args), mustMarshalJSON(t, native))
				rows := transcript.ParseLine(1, []byte(line), &transcript.Meta{})
				if len(rows) != 2 || rows[1].WorkOperation == nil {
					t.Fatalf("%s did not project the send result: %+v", name, rows)
				}
				want := proto.WorkOperation{ID: "review-call", Kind: "agent_send", Outcome: "delivered", Evidence: "structured", InputID: receipt.InputID,
					MachineID: peer.MachineID, SessionID: proto.SessionID(peer.SessionID), SessionTitle: peer.Title}
				if got := rows[1].WorkOperation; !reflect.DeepEqual(*got, want) {
					t.Fatalf("%s: operation %+v, want %+v", name, got, want)
				}
			}
		})
	}
}

// assertSendReceipt checks the receipt of a message: which input went to which Agent, and no assignment.
func assertSendReceipt(t *testing.T, result proto.ToolResult, delivery string) {
	t.Helper()
	r := workReceipt(t, "agent_send", result)
	if result.IsError || r.TodoID != "" || r.Delivery != delivery || r.MachineID == "" || r.SessionID == "" ||
		r.InputID == "" || r.At != "input:"+r.InputID {
		t.Fatalf("receipt: %+v; want delivery=%q of one input and no assignment", r, delivery)
	}
}

func workReceipt(t *testing.T, tool string, result proto.ToolResult) proto.WorkReceipt {
	t.Helper()
	var payload struct {
		Receipt proto.WorkReceipt `json:"persona_work_receipt"`
	}
	if err := json.Unmarshal(result.StructuredContent, &payload); err != nil || payload.Receipt.V != 1 || payload.Receipt.Tool != tool {
		t.Fatalf("expected %s work receipt, got %s (%v)", tool, result.StructuredContent, err)
	}
	if strings.Contains(resultText(result), "\nPersona delivery: ") {
		t.Fatalf("text contains an embedded delivery receipt: %q", resultText(result))
	}
	return payload.Receipt
}

// taskCardWake is the wake on task todoID's card in conversation conv ("" without one, or without a body).
func taskCardWake(s *Service, conv, todoID string) string {
	items, _, _ := s.feed(context.Background(), conv, time.Time{})
	for _, it := range items {
		if it.Kind != feedTask || it.Ref != todoID {
			continue
		}
		var body taskCardBody
		if len(it.Body) > 0 && json.Unmarshal(it.Body, &body) != nil {
			return "unreadable"
		}
		return body.Wake
	}
	return ""
}

func TestAgentSendReportsUncertainDelivery(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		uncertain bool
	}{
		{"relayed deadline", relayedDeadline, true},
		{"node failed after writing", nodeAfterWrite, true},
		{"could not read the write receipt", nil, true},
		{"node refused before writing", nodeRefused, false},
		{"request never written", rpc.NotSent(context.DeadlineExceeded), false},
	} {
		{
			t.Run(tc.name, func(t *testing.T) {
				s, f := newQuietService(t)
				secretary(f)
				failSends(f, tc.err)
				if tc.err == nil {
					f.answerNode(DeviceSessionSend, unreadableWriteReceipt)
				}
				args := map[string]any{"session_id": "sec00001", "text": "Check the weekly figures"}
				res, err := runResult(t, s, "conv1", "agent_send", args)
				if err == nil || tc.err != nil && !errors.Is(err, tc.err) || strings.Contains(err.Error(), "check with agent_read before sending again") != tc.uncertain {
					t.Errorf("agent_send returned %v; uncertain = %t", err, tc.uncertain)
				}
				failure := toolreg.Result(res, err)
				receipt := workReceipt(t, "agent_send", failure)
				want := "failed"
				if tc.uncertain {
					want = proto.InputUnconfirmed
				}
				if !failure.IsError || resultText(failure) != err.Error() || receipt.TodoID != "" || receipt.Delivery != want ||
					receipt.InputID == "" || receipt.At != "input:"+receipt.InputID || receipt.MachineID != "box" || receipt.SessionID != "sec00001" {
					t.Errorf("send failure lost its input or claimed an assignment: %+v, %+v", failure, receipt)
				}
				if sends := sessionSendCalls(f); len(sends) != 1 || sends[0]["client_msg_id"] != receipt.InputID {
					t.Errorf("send attempts did not match receipt input %q: %v", receipt.InputID, sends)
				}
				if !tc.uncertain {
					failSends(f, nil)
					if _, err := runJSON(t, s, "conv1", "agent_send", args); err != nil || len(sentToAgent(f)) != 1 {
						t.Errorf("retry after a definite refusal: %v; delivered = %v", err, sentToAgent(f))
					}
				}
			})
		}
	}
}

// replyTasks are the ways a reply's task comes: left out, null, and the zero values a runtime that fills in every field
// of a tool's schema sends (blank title, blank or no done_when, no check_in, each of them null).
var replyTasks = []string{``, `null`, `{}`, `{"title":""}`, `{"title":"","done_when":[]}`,
	`{"title":"  ","done_when":[]}`, `{"title":"","done_when":[""," "]}`,
	`{"title":null,"done_when":null}`}

// handOffTasks say something, or are no object: sessions that listed the tool before task_plan took hand-offs over still
// send them, and a refusal is the only honest answer to work nobody would track.
var handOffTasks = []string{`{"title":"Weekly numbers"}`, `{"done_when":["the sheet link is posted"]}`, `{"check_in":"30m"}`,
	`"Weekly numbers"`, `""`, `[]`, `true`, `0`, `{"title":123}`, `{"done_when":"a PR"}`, `{"check_in":30}`,
	`{"titel":"Weekly numbers"}`, `{"supervisor":true}`}

// sendArgs are agent_send's arguments to agent sid of box, with task as raw JSON ("": left out).
func sendArgs(sid, text, task string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"session_id": sid, "text": text})
	if task == "" {
		return b
	}
	return json.RawMessage(strings.TrimSuffix(string(b), "}") + `,"task":` + task + `}`)
}

// boxAgent is an idle agent sid on box, its title its id.
func boxAgent(sid string) proto.Session {
	return proto.Session{SessionID: sid, MachineID: "box", Cwd: "/code/" + sid, Agent: "claude", Title: sid, Status: proto.StatusIdle,
		State: proto.StateIdle, UpdatedAt: time.Now()}
}

// onBoxTask puts agent sid of box on a new todo of origin ("": the user's own), supervised by origin when doneWhen is
// given, closed when closed.
func onBoxTask(t *testing.T, s *Service, sid, origin string, closed bool, doneWhen ...string) Todo {
	t.Helper()
	ctx := t.Context()
	todo, err := s.createTodo(ctx, "Task of "+sid, "notes of "+sid, origin, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(doneWhen) > 0 {
		s.superviseTodo(ctx, todo.ID, origin, doneWhen, 30)
	}
	if err := s.linkTodoAgent(ctx, todo.ID, "box", sid, todo.Title, "/code/"+sid, "claude"); err != nil {
		t.Fatal(err)
	}
	if closed {
		closeTodoNow(t, s, todo.ID)
	}
	return todo
}

// sendOnTask puts Agent sid of box on an open task of the main conversation and sends it text.
func sendOnTask(t *testing.T, s *Service, sid, text string) (proto.ToolResult, error) {
	t.Helper()
	onBoxTask(t, s, sid, "conv1", false, "It is done")
	return runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": sid, "text": text})
}

// taskLedger is every todo as stored (the user's own included: todosOf leaves them out) and every item of these
// conversations' feeds, for a before and after that a send must leave alone.
func taskLedger(t *testing.T, s *Service, convs ...string) string {
	t.Helper()
	todoRead := s.todos.Read()
	todos := make([]Todo, 0, todoRead.Count())
	for _, td := range todoRead.Entries() {
		todos = append(todos, copyTodoLocked(td))
	}
	todoRead.Close()
	slices.SortFunc(todos, func(a, b Todo) int { return strings.Compare(a.ID, b.ID) })
	feeds := map[string][]FeedItem{}
	for _, c := range convs {
		items, _, err := s.feed(t.Context(), c, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		feeds[c] = items
	}
	b, err := json.Marshal(map[string]any{"todos": todos, "feeds": feeds})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A task that says nothing is no task: a reply goes as a plain agent_send from any conversation, with a plain receipt.
// No todo is made and none changes (owner, supervisor, criteria, title, notes, links), no feed gets a line, an agent on
// another conversation's supervised task (the reported case: an older conversation's) hears it as a side conversation
// and that task stays theirs, an agent that is not running is resumed, and a read-only agent is still refused.
func TestAgentSendEmptyTaskIsAReply(t *testing.T) {
	for _, task := range replyTasks {
		t.Run(cmp.Or(task, "omitted"), func(t *testing.T) {
			s, f := newQuietService(t)
			ctx := t.Context()
			ro := boxAgent("ro000001")
			ro.SourceKind, ro.Capabilities, ro.ReadOnlyReason = "codex_history", &proto.SessionCapabilities{Read: true}, "read only"
			offline := boxAgent("peeroff1")
			offline.Status, offline.State = proto.StatusOffline, ""
			f.setSessions("box", boxAgent("free0001"), boxAgent("peer0001"), boxAgent("user0001"), boxAgent("mine0001"),
				boxAgent("manual01"), boxAgent("done0001"), offline, ro)
			onBoxTask(t, s, "peer0001", "conv2", false, "peer criteria") // another (older) conversation's supervised task
			onBoxTask(t, s, "peeroff1", "conv2", false, "peer criteria") // the same, its agent not running
			onBoxTask(t, s, "user0001", "", false)                       // the user's own todo
			onBoxTask(t, s, "mine0001", "conv1", false, "my criteria")   // the main conversation's own task
			onBoxTask(t, s, "manual01", "conv2", false)                  // another conversation's task, not supervised
			onBoxTask(t, s, "done0001", "conv2", true, "done criteria")  // another conversation's closed task
			before := taskLedger(t, s, "conv1", "conv2")

			side := prompts.RenderSideConversation("A reply")
			for _, c := range []struct{ self, sid, receipt, sent string }{
				{"conv1", "free0001", "Sent to free0001 on box.", "A reply"},
				{"conv1", "peer0001", "Sent to peer0001 on box.", side},
				{"conv1", "user0001", "Sent to user0001 on box.", "A reply"},
				{"conv1", "mine0001", "Sent to mine0001 on box.", "A reply"},
				{"conv1", "manual01", "Sent to manual01 on box.", "A reply"},
				{"conv1", "done0001", "Sent to done0001 on box.", "A reply"},
				{"conv2", "free0001", "Sent to free0001 on box.", "A reply"}, // a reply from a conversation that is not the main one
			} {
				n := len(sentToAgent(f))
				res, err := s.runToolResult(ctx, "server", c.self, "agent_send", sendArgs(c.sid, "A reply", task))
				if err != nil || resultText(res) != c.receipt {
					t.Fatalf("%s to %s: %q %v", c.self, c.sid, resultText(res), err)
				}
				assertSendReceipt(t, res, "delivered")
				if sent := sentToAgent(f); len(sent) != n+1 || sent[n] != c.sent {
					t.Fatalf("%s to %s: sent %q", c.self, c.sid, sent[n:])
				}
			}
			n := len(sentToAgent(f))
			if _, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs("peeroff1", "A reply", task)); err == nil {
				t.Fatal("an empty task silently resumed an offline agent without provenance")
			}
			if len(sentToAgent(f)) != n {
				t.Fatal("the unknown stopped agent received a message")
			}
			n = len(sentToAgent(f))
			if _, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs("ro000001", "A reply", task)); err == nil ||
				err.Error() != "this Agent is view-only: read only" || len(sentToAgent(f)) != n {
				t.Fatalf("read-only agent: %v", err)
			}
			if after := taskLedger(t, s, "conv1", "conv2"); after != before {
				t.Fatalf("a reply changed the tasks:\n%s\nwas\n%s", after, before)
			}
		})
	}
}

// agent_send only messages: work it is asked to hand out is refused before anything is sent or written, and the refusal
// says how task_plan gives it to the same Agent. The tool the conversations get has no task any more.
func TestAgentSendHandsOutNoWork(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("free0001"))
	before := taskLedger(t, s, "conv1")
	for _, task := range handOffTasks {
		res, err := s.runToolResult(t.Context(), "server", "conv1", "agent_send", sendArgs("free0001", "Pull the weekly numbers", task))
		if err == nil || !strings.Contains(err.Error(), "task_plan and agent:") || workReceipt(t, "agent_send", toolreg.Result(res, err)).ErrorCode != proto.WorkErrorInvalidArguments {
			t.Fatalf("%s: %v", task, err)
		}
	}
	if sent := sentToAgent(f); len(sent) != 0 || taskLedger(t, s, "conv1") != before {
		t.Fatalf("a refused hand-off was sent or written: %q", sent)
	}
	for _, tool := range s.Tools(t.Context()) {
		if tool.Name == "agent_send" && strings.Contains(string(tool.InputSchema), `"task"`) {
			t.Fatalf("agent_send still offers a task: %s", tool.InputSchema)
		}
	}
}

// A message can move the next check of the task its Agent is on, as long as this conversation supervises it. Nothing goes
// with a time that is none.
func TestAgentSendMovesTheNextCheckOfItsTask(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("mine0001"), boxAgent("peer0001"), boxAgent("free0001"))
	mine, theirs := onBoxTask(t, s, "mine0001", "conv1", false, "It is done"), onBoxTask(t, s, "peer0001", "conv2", false, "It is done")
	send := func(sid, in string) (string, error) {
		return runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": sid, "text": "Keep going", "next_check_in": in})
	}
	if _, err := send("mine0001", "whenever"); err == nil || !strings.Contains(err.Error(), "next_check_in") || len(sentToAgent(f)) != 0 {
		t.Fatalf("%v, sent %q", err, sentToAgent(f))
	}
	due := func(id string) time.Duration {
		at := todoNow(s, id).Supervision.NextCheckAt
		if at == nil {
			return 0
		}
		return time.Until(*at).Round(time.Minute)
	}
	if res, err := send("mine0001", "3h"); err != nil || due(mine.ID) != 3*time.Hour || !strings.Contains(res, "next check of "+mine.ID) {
		t.Fatalf("%q %v, due in %v", res, err, due(mine.ID))
	}
	before := due(theirs.ID)
	for _, sid := range []string{"peer0001", "free0001"} {
		if res, err := send(sid, "3h"); err != nil || !strings.Contains(res, "No check was moved") || due(theirs.ID) != before {
			t.Fatalf("%s: %q %v, theirs due in %v", sid, res, err, due(theirs.ID))
		}
	}
}

// A message to an Agent in the same space goes at once, an empty task is no reason to refuse it, and it makes no task or feed line.
func TestAgentSendEmptyTaskInSpaceGoesDirectly(t *testing.T) {
	f := spaceHub()
	f.sessions["server"] = append(f.sessions["server"], proto.Session{SessionID: "code-0000-0000", Cwd: "/home/me/.persona/tracks/qa-private/work", Agent: "claude",
		Status: proto.StatusIdle, Title: "app"})
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-0000-0000" })
	args := `{"session_id":"code-0000-0000","text":"Chart my sleep","task":{"title":"","done_when":[]}}`
	if out, isErr := spaceTool(t, s, "sleep-000-0000", "agent_send", args); isErr || !strings.Contains(out, "Sent to app on ") ||
		len(s.pendingQuestions()) != 0 || len(sentToAgent(f)) != 1 || sentToAgent(f)[0] != "Chart my sleep" {
		t.Fatalf("allowed: %s, sent %q", out, sentToAgent(f))
	}
	if n, feed := len(s.todosOf(context.Background(), "*")), feedKinds(s, "sleep-000-0000")+feedKinds(s, "main-0000-0000"); n != 0 || feed != "" {
		t.Fatalf("%d todos, feed %q", n, feed)
	}
}

// /exit or /quit sent as a reply to an agent on a task another conversation supervises is refused before anything is
// sent (#3537), with the task left out, null or empty: wrapped as a side conversation it would only be typed in while
// the tool said it went, and the agent that task runs on is not this conversation's to close. To an agent on no task,
// on the conversation's own task, on the user's own todo or on another conversation's unsupervised task it still goes
// bare (the node closes it), and the supervising conversation still closes its own.
func TestAgentSendExitToAnotherConversationsAgentIsRefused(t *testing.T) {
	for _, task := range []string{``, `null`, `{"title":"","done_when":[]}`} {
		t.Run(cmp.Or(task, "omitted"), func(t *testing.T) {
			s, f := newQuietService(t)
			ctx := t.Context()
			offline := boxAgent("peeroff1")
			offline.Status, offline.State = proto.StatusOffline, ""
			f.setSessions("box", boxAgent("free0001"), boxAgent("peer0001"), boxAgent("user0001"), boxAgent("mine0001"),
				boxAgent("manual01"), offline)
			peer := onBoxTask(t, s, "peer0001", "conv2", false, "peer criteria")
			peerOff := onBoxTask(t, s, "peeroff1", "conv2", false, "peer criteria")
			onBoxTask(t, s, "user0001", "", false)
			onBoxTask(t, s, "mine0001", "conv1", false, "my criteria")
			onBoxTask(t, s, "manual01", "conv2", false)
			before := taskLedger(t, s, "conv1", "conv2")

			for _, c := range []struct {
				sid, text string
				todo      Todo
			}{{"peer0001", "/exit", peer}, {"peer0001", " /quit\n", peer}} {
				if res, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs(c.sid, c.text, task)); err == nil ||
					err.Error() != exitRefusal(c.sid, c.todo, c.text) {
					t.Fatalf("%q to %s: %q %v", c.text, c.sid, res, err)
				}
			}
			if res, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs("peeroff1", "/exit", task)); err != nil ||
				res != "peeroff1 has already stopped: nothing was sent." {
				t.Fatalf("stopped /exit: %q %v (task %s)", res, err, peerOff.ID)
			}
			if task == "" { // interrupt's text is refused the same way, before the turn is stopped
				args := json.RawMessage(`{"session_id":"peer0001","text":"/exit","interrupt":true}`)
				if res, err := s.runTool(ctx, "server", "conv1", "agent_send", args); err == nil || err.Error() != exitRefusal("peer0001", peer, "/exit") {
					t.Fatalf("agent_send interrupt /exit: %q %v", res, err)
				}
				if got := f.interrupted(); len(got) != 0 {
					t.Fatalf("interrupted %v", got)
				}
			}
			if sent := sentToAgent(f); len(sent) != 0 {
				t.Fatalf("a refused /exit was sent: %q", sent)
			}
			for _, sid := range []string{"free0001", "user0001", "mine0001", "manual01"} {
				if res, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs(sid, "/exit", task)); err != nil || res != "Sent to "+sid+" on box." {
					t.Fatalf("/exit to %s: %q %v", sid, res, err)
				}
			}
			if res, err := s.runTool(ctx, "server", "conv2", "agent_send", sendArgs("peer0001", "/exit", task)); err != nil ||
				res != "Sent to peer0001 on box." {
				t.Fatalf("/exit from the supervisor: %q %v", res, err)
			}
			if sent := sentToAgent(f); !slices.Equal(sent, []string{"/exit", "/exit", "/exit", "/exit", "/exit"}) {
				t.Fatalf("sent %q", sent)
			}
			// With an attachment the text is no command (the node closes nothing): it goes as any reply does.
			newFakeFiles(f, map[string][]byte{"/x/conv1/images/1.png": []byte("png-bytes")})
			ownerAttached(s, "conv1", "m-pic", "这张图 /x/conv1/images/1.png")
			args := json.RawMessage(strings.TrimSuffix(string(sendArgs("peer0001", "/exit", task)), "}") + `,"attachments":[1]}`)
			if res, err := s.runTool(ctx, "server", "conv1", "agent_send", args); err != nil || !strings.HasPrefix(res, "Sent to peer0001 on box.") {
				t.Fatalf("/exit with an attachment: %q %v", res, err)
			}
			if sent := sentToAgent(f); len(sent) != 6 || !strings.HasPrefix(sent[5], prompts.RenderSideConversation("/exit")) {
				t.Fatalf("/exit with an attachment: sent %q", sent[5:])
			}
			if after := taskLedger(t, s, "conv1", "conv2"); after != before {
				t.Fatalf("/exit changed the tasks:\n%s\nwas\n%s", after, before)
			}
		})
	}
}

// exitRefusal is agent_send's answer to /exit for agent sid on another conversation's task todo.
func exitRefusal(sid string, todo Todo, text string) string {
	return fmt.Sprintf("%s works for task %q (%s) of another conversation: %s asks to close the agent that task runs on, which is not "+
		"this conversation's to do; nothing was sent or stopped. The user can close it in the app, or with agent_archive and close "+
		"once it is idle and they confirm on the phone", sid, todo.Title, todo.ID, strings.TrimSpace(text))
}

// From the health space the refusal comes before the phone is asked: no card, nothing sent.
func TestAgentSendExitToAnotherConversationsAgentAsksNothing(t *testing.T) {
	f := spaceHub()
	f.sessions["server"] = append(f.sessions["server"], proto.Session{SessionID: "code-0000-0000", Cwd: "/home/me/.persona/tracks/qa-private/work", Agent: "claude",
		Status: proto.StatusIdle, Title: "app"})
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-0000-0000" })
	ctx := t.Context()
	todo, err := s.createTodo(ctx, "Chart the app", "notes", "main-0000-0000", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "main-0000-0000", []string{"a chart"}, 30)
	if err := s.linkTodoAgent(ctx, todo.ID, "server", "code-0000-0000", todo.Title, "/home/me/.persona/tracks/qa-private/work", "claude"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var out string
	var isErr bool
	go func() {
		defer close(done)
		out, isErr = spaceTool(t, s, "sleep-000-0000", "agent_send", `{"session_id":"code-0000-0000","text":"/exit"}`)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("waited for the phone: %+v", s.pendingQuestions())
	}
	if !isErr || !strings.Contains(out, "asks to close the agent that task runs on") || len(s.pendingQuestions()) != 0 ||
		len(sentToAgent(f)) != 0 {
		t.Fatalf("%s, sent %q", out, sentToAgent(f))
	}
}

func TestAgentSendReportsANativeAntigravityQueueReceipt(t *testing.T) {
	s, f := newQuietService(t)
	c := boxAgent("agy-fixture")
	c.Agent, c.Status, c.State = "agy", proto.StatusWorking, proto.StateWorking
	f.setSessions("box", c)
	var inputID string
	f.answerNode(DeviceSessionSend, func(_ string, args json.RawMessage) (any, error) {
		var params struct {
			ID string `json:"client_msg_id"`
		}
		if err := json.Unmarshal(args, &params); err != nil {
			return nil, err
		}
		inputID = params.ID
		return map[string]any{"ok": true, "queued": true, "delivered": "queued"}, nil
	})
	reply, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": c.SessionID, "text": "after this turn"})
	if err != nil || !strings.Contains(resultText(reply), "Queued for ") || !strings.Contains(resultText(reply), "once what it is doing now ends") {
		t.Fatalf("agent_send queue reply = %+v, %v", reply, err)
	}
	receipt := workReceipt(t, "agent_send", reply)
	if inputID == "" || receipt.InputID != inputID || receipt.MachineID != "box" || receipt.SessionID != c.SessionID {
		t.Fatalf("receipt did not address the exact queued input: %+v", receipt)
	}
	assertSendReceipt(t, reply, "waiting")
}

func withoutAgentSendAnchor(t *testing.T, result proto.ToolResult, params map[string]any) map[string]any {
	t.Helper()
	id, _ := params["client_msg_id"].(string)
	r := workReceipt(t, "agent_send", result)
	if !strings.HasPrefix(id, "agent-send-") || r.InputID != id || r.At != "input:"+id {
		t.Fatalf("receipt does not match the client message ID %q: %+v", id, r)
	}
	rest := maps.Clone(params)
	delete(rest, "client_msg_id")
	return rest
}

func TestAgentSendReportsOwnerInteractionQueueReceipt(t *testing.T) {
	s, f := newQuietService(t)
	agent := boxAgent("question-fixture")
	agent.Status, agent.State = proto.StatusBlocked, proto.StateNeedsYou
	f.setSessions("box", agent)
	var sent int
	f.answerNode(DeviceSessionSend, func(_ string, _ json.RawMessage) (any, error) {
		sent++
		return map[string]any{"ok": true, "queued": true, "held_for_interaction": true}, nil
	})
	reply, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": agent.SessionID, "text": "After the answer"})
	if err != nil || sent != 1 || !strings.Contains(resultText(reply), "once the owner answers or closes") {
		t.Fatalf("agent_send receipt = %+v, error=%v, calls=%d", reply, err, sent)
	}
	assertSendReceipt(t, reply, "waiting")
}

func TestAgentSendReceiptUsesDesktopInputEvidence(t *testing.T) {
	for _, state := range []string{proto.InputVisible, proto.InputAccepted, proto.InputUnconfirmed, proto.InputHeld, proto.InputExpired} {
		t.Run(state, func(t *testing.T) {
			s, f := newQuietService(t)
			c := boxAgent("desktop-fixture")
			c.SourceKind, c.Capabilities = proto.SourceClaudeDesktop, &proto.SessionCapabilities{Read: true, Send: true}
			f.setSessions("box", c)
			f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) {
				return agentSendReply{OK: true, Input: proto.InputReceipt{State: state}}, nil
			})
			reply, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": c.SessionID, "text": "Review the result"})
			if err != nil {
				t.Fatal(err)
			}
			assertSendReceipt(t, reply, state)
			if want := map[string]string{proto.InputHeld: proto.InputReasonPermission, proto.InputExpired: proto.InputReasonExpired}[state]; workReceipt(t, "agent_send", reply).Reason != want {
				t.Fatalf("%s receipt reason: %s, want %q", state, reply.StructuredContent, want)
			}
			if got := feedKinds(s, "conv1"); got != "" || todoCount(s) != 0 {
				t.Fatalf("a message left %q in the feed and %d to-dos", got, todoCount(s))
			}
		})
	}
}

func TestDialogRefusalKeepsNodeDetailsAndUsesTheTargetSession(t *testing.T) {
	s, _ := newQuietService(t)
	target := proto.Session{MachineID: "box", SessionID: "agent"}
	for _, data := range []string{`{"dialog":"Pick","session_id":"other","future":{"n":9007199254740993}}`, `null`} {
		node := &rpc.Error{Code: screen.DialogOpen, Message: "dialog", Data: json.RawMessage(data)}
		got := s.dialogRefusal(t.Context(), target, node)
		var projected *rpc.Error
		if !errors.As(got, &projected) || projected.Code != node.Code || projected.Message != node.Message || string(node.Data) != data {
			t.Fatalf("refusal %v", got)
		}
		var fields struct {
			Machine string          `json:"machine_id"`
			Session string          `json:"session_id"`
			Dialog  string          `json:"dialog"`
			Future  json.RawMessage `json:"future"`
		}
		if err := json.Unmarshal(projected.Data, &fields); err != nil || fields.Machine != "box" || fields.Session != "agent" {
			t.Fatalf("target %s, %v", projected.Data, err)
		}
		if data != "null" && (fields.Dialog != "Pick" || string(fields.Future) != `{"n":9007199254740993}`) {
			t.Fatalf("node details %s", projected.Data)
		}
	}
}
