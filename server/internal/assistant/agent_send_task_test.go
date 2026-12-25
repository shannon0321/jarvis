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

// agent_send with task hands new work to an agent already running: the message goes as written, and the agent becomes
// a supervised task of the main conversation (a todo with the instruction as its notes, the agent linked, done_when
// kept, the task card and what it was told in the feed).
// withCriteria is text as an Agent handed a task gets it: the task's numbered criteria follow, as a new task's prompt
// has them (task_done_when); without criteria, the text alone.
func withCriteria(text string, criteria ...string) string {
	if len(criteria) == 0 {
		return text
	}
	return text + "\n\n" + prompts.RenderTaskDoneWhen(criteria)
}

func TestAgentSendTaskMakesATask(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	res, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "把周报数据拉一下",
		"task": map[string]any{"title": "拉周报数据", "done_when": []string{"表格链接贴回来"}, "check_in": "40m"}})
	if err != nil {
		t.Fatal(err)
	}
	if sent := sentToAgent(f); len(sent) != 1 || sent[0] != withCriteria("把周报数据拉一下", "表格链接贴回来") {
		t.Fatalf("sent %q", sent)
	}
	todo := onlyTodo(s)
	assertAssignmentReceipt(t, res, todo.ID, "delivered")
	if !strings.Contains(resultText(res), todo.ID) || todo.Title != "拉周报数据" || todo.Origin != "conv1" || todo.Notes != "把周报数据拉一下" ||
		len(todo.Agents) != 1 || todo.Agents[0].SessionID != "sec00001" {
		t.Fatalf("task: %+v\n%+v", res, todo)
	}
	if v := todo.Supervision; v == nil || v.Supervisor != "conv1" || len(v.DoneWhen) != 1 || v.DoneWhen[0] != "表格链接贴回来" || v.NextCheckAt == nil || time.Until(*v.NextCheckAt) < 39*time.Minute {
		t.Fatalf("supervision: %+v", todo.Supervision)
	}
	if got := feedKinds(s, "conv1"); got != "task,routed" {
		t.Fatalf("feed: %s", got)
	}
	// the agent was running before the task: its card says so (#5096, the clients' Already active)
	if got := taskCardWake(s, "conv1", todo.ID); got != wakeActive {
		t.Fatalf("card wake %q", got)
	}
}

func TestAgentSendReceiptBindsDuplicateTitlesThroughMCP(t *testing.T) {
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
			"session_id": c.SessionID, "text": "Check " + c.SessionID, "task": map[string]any{"title": "Same title"},
		}, true, false)
		r := workReceipt(t, "agent_send", res)
		todo, ok := s.openTodoOfAgent("box", c.SessionID)
		if !ok || todo.Title != "Same title" || r.MachineID != "box" || r.SessionID != c.SessionID {
			t.Fatalf("receipt %+v did not address the assigned Agent and to-do %+v", r, todo)
		}
		assertAssignmentReceipt(t, res, todo.ID, "delivered")
		seen[c.SessionID] = r
	}
	sent := sessionSendCalls(f)
	if len(sent) != 2 || seen[first.SessionID].TodoID == seen[second.SessionID].TodoID ||
		seen[first.SessionID].InputID == seen[second.SessionID].InputID {
		t.Fatalf("duplicate titles merged two assignments: receipts=%+v, sends=%d", seen, len(sent))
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

// An explicitly resumed, known non-user stop says Resumed, not Already active.
func TestAgentSendTaskToAClosedAgentResumesIt(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", stoppedBoxAgent("sec00001"))
	resumingNode(f)
	res, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "把周报数据拉一下",
		"task": map[string]any{"title": "拉周报数据"}})
	if err != nil {
		t.Fatal(err)
	}
	assertAssignmentReceipt(t, res, onlyTodo(s).ID, "delivered")
	if got := taskCardWake(s, "conv1", onlyTodo(s).ID); got != wakeResumed {
		t.Fatalf("card wake %q", got)
	}
}

func assertAssignmentReceipt(t *testing.T, result proto.ToolResult, todoID, delivery string) {
	t.Helper()
	r := workReceipt(t, "agent_send", result)
	if result.IsError || r.TodoID != todoID || r.Delivery != delivery || r.MachineID == "" || r.SessionID == "" ||
		r.InputID == "" || r.At != "input:"+r.InputID {
		t.Fatalf("receipt does not bind input and assignment: %+v; want todo=%q, delivery=%q", r, todoID, delivery)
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

// A task handed without a title is named as task_plan's are (#3020): the instruction cleaned now, not its first 40
// characters, and the model's name for it once it answers; the instruction stays the notes, as written.
func TestAgentSendTaskWithoutATitleIsNamed(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	f.mu.Lock()
	f.todoTitleReply = "整理周报数据"
	f.mu.Unlock()
	text := "ultrathink 主人 11-05 19:47 的反馈，已授权直接开工：把周报数据拉一下，按部门汇总，再把表格链接贴回来给我看一眼" // i18n-ignore
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": text,
		"task": map[string]any{"done_when": []string{"表格链接贴回来"}}}); err != nil { // i18n-ignore
		t.Fatal(err)
	}
	todo := onlyTodo(s)
	if strings.HasPrefix(todo.Title, "ultrathink") || strings.Contains(todo.Title, "11-05") || todo.Notes != text {
		t.Fatalf("made with %q (notes %q)", todo.Title, todo.Notes)
	}
	f.mu.Lock()
	asked := len(f.todoTitleAsked)
	f.mu.Unlock()
	if asked != 0 {
		t.Fatalf("expected zero model calls, got %d", asked)
	}
}

// An adopted agent's task is named deterministically: a real title stays, one that reads as a prompt is cleaned.
func TestAgentSendTaskAdoptedTitle(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "go on",
		"task": map[string]any{"title": "ultrathink 已授权直接开工：拉周报数据"}}); err != nil { // i18n-ignore
		t.Fatal(err)
	}
	if got := onlyTodo(s).Title; got != "拉周报数据" { // i18n-ignore
		t.Fatalf("title %q", got)
	}
}

// An explicit attempt to edit an Agent's assignment leaves its task and criteria alone. Plain text still reaches it.
func TestAgentSendRefusesToEditTheExistingAssignment(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "把周报数据拉一下",
		"task": map[string]any{"title": "拉周报数据", "done_when": []string{"表格链接贴回来"}}}); err != nil {
		t.Fatal(err)
	}
	id := onlyTodo(s).ID
	for _, title := range []string{"拉周报数据", "订会议室"} {
		_, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "再加一列",
			"task": map[string]any{"todo_id": id, "title": title, "done_when": []string{"别的标准"}}})
		if err == nil || !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "todo_update") {
			t.Fatalf("already assigned: %v", err)
		}
	}
	todo := onlyTodo(s)
	if todo.ID != id || len(todo.Supervision.DoneWhen) != 1 || todo.Supervision.DoneWhen[0] != "表格链接贴回来" || todoCount(s) != 1 {
		t.Fatalf("a repeated assignment changed the task: %+v", todo)
	}
	if sent := sentToAgent(f); len(sent) != 1 {
		t.Fatalf("sent %q", sent)
	}
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "再加上上周对比"}); err != nil {
		t.Fatal(err)
	}
	if sent := sentToAgent(f); len(sent) != 2 || !strings.Contains(sent[1], "再加上上周对比") {
		t.Fatalf("plain steering did not reach the Agent: %q", sent)
	}
}

// A side conversation may hand new work to an existing agent. The card keeps that origin while main supervises it;
// another hand-off of the same task and an ordinary reply do not create more cards (#5732).
func TestAgentSendTaskFromSideIsSupervisedByMain(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	args := map[string]any{"session_id": "sec00001", "text": "把周报数据拉一下",
		"task": map[string]any{"title": "拉周报数据", "done_when": []string{"表格链接贴回来"}}}
	res, err := runJSON(t, s, "conv2", "agent_send", args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "main conversation") {
		t.Fatalf("the result does not name main supervision: %s", res)
	}
	todo := onlyTodo(s)
	if todo.Origin != "conv2" || todo.Supervision == nil || todo.Supervision.Supervisor != "conv1" {
		t.Fatalf("todo = %+v", todo)
	}
	if _, err := runJSON(t, s, "conv2", "agent_send", map[string]any{"session_id": "sec00001", "text": "再加上上周对比",
		"task": map[string]any{"todo_id": todo.ID, "title": "拉周报数据"}}); err != nil {
		t.Fatalf("repeat of the same assignment: %v", err)
	}
	if _, err := runJSON(t, s, "conv2", "agent_send", map[string]any{"session_id": "sec00001", "text": "进展如何"}); err != nil {
		t.Fatal(err)
	}
	if got := todoNow(s, todo.ID).Supervision; got == nil || got.Supervisor != "conv1" {
		t.Fatalf("a repeated side hand-off stole main supervision: %+v", got)
	}
	if _, err := runJSON(t, s, "conv2", "todo_update", map[string]any{"id": todo.ID, "why": "main remains the supervisor", "done_when": []string{"上周对比"}}); err == nil {
		t.Fatal("the side conversation gained acceptance authority from agent_send")
	}
	if todoCount(s) != 1 || todoNow(s, todo.ID).ID != todo.ID {
		t.Fatalf("duplicate task: %+v", todoNow(s, todo.ID))
	}
}

// An agent working for the user's own todo or another conversation's task stays theirs: refused with why, nothing
// sent, no todo made.
func TestAgentSendTaskRefusesWhatIsNotItsOwn(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	secretary(f)
	args := map[string]any{"machine": "box", "session_id": "sec00001", "text": "把周报数据拉一下", "task": map[string]any{"title": "拉周报数据"}}
	for _, origin := range []string{"", "conv2"} { // the user's own todo, another conversation's task
		theirs, err := s.createTodo(ctx, "别人的", "x", origin, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.linkTodoAgent(ctx, theirs.ID, "box", "sec00001", "秘书", "/code/desk", "claude"); err != nil {
			t.Fatal(err)
		}
		before := len(s.todosOf(ctx, "*"))
		_, err = runJSON(t, s, "conv1", "agent_send", args)
		if err == nil || !strings.Contains(err.Error(), theirs.ID) || !strings.Contains(err.Error(), "nothing was sent") {
			t.Fatalf("origin %q: %v", origin, err)
		}
		if n := len(s.todosOf(ctx, "*")); n != before {
			t.Fatalf("origin %q: %d todos, %d before", origin, n, before)
		}
		if err := s.failTodo(ctx, theirs.ID, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if sent := sentToAgent(f); len(sent) != 0 {
		t.Fatalf("sent %q", sent)
	}
}

// A send that fails makes no task: the todo made for it is taken back (no closed task keeps the agent, whose agent
// would be closed with it), and the conversation shows nothing. When the machine only did not answer in time (a resume
// can go on after the wait), the text may still arrive: the task stays, with its card.
func TestAgentSendTaskFailedSend(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	args := map[string]any{"session_id": "sec00001", "text": "把周报数据拉一下", "task": map[string]any{"title": "拉周报数据"}}
	f.failSend = errors.New("dialog_open")
	if _, err := runJSON(t, s, "conv1", "agent_send", args); err == nil || !strings.Contains(err.Error(), "dialog_open") {
		t.Fatalf("err %v", err)
	}
	if n := len(s.todosOf(t.Context(), "*")); n != 0 {
		t.Fatalf("%d todos", n)
	}
	if _, ok := s.openTodoOfAgent("box", "sec00001"); ok || feedKinds(s, "conv1") != "" {
		t.Fatalf("left behind: feed %q", feedKinds(s, "conv1"))
	}

	f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Cwd: "/code/desk", Agent: "claude", Title: "秘书",
		Status: proto.StatusOffline, UpdatedAt: time.Now(), Capabilities: &proto.SessionCapabilities{Read: true, Send: true}})
	// A fresh, sendable fork can still start on its first message; this is not an unknown stopped terminal.
	f.failSend = context.DeadlineExceeded
	if _, err := runJSON(t, s, "conv1", "agent_send", args); err == nil || !strings.Contains(err.Error(), "may still arrive") {
		t.Fatalf("unknown: %v", err)
	}
	if todo := onlyTodo(s); todo.DoneAt != nil || len(todo.Agents) != 1 || feedKinds(s, "conv1") != "task" {
		t.Fatalf("unknown: %+v, feed %q", todo, feedKinds(s, "conv1"))
	}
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
		for _, handoff := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/handoff=%t", tc.name, handoff), func(t *testing.T) {
				s, f := newQuietService(t)
				secretary(f)
				failSends(f, tc.err)
				if tc.err == nil {
					f.answerNode(DeviceSessionSend, unreadableWriteReceipt)
				}
				args := map[string]any{"session_id": "sec00001", "text": "Check the weekly figures"}
				if handoff {
					args["task"] = map[string]any{"title": "Weekly figures"}
				}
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
				_, kept := s.openTodoOfAgent("box", "sec00001")
				if want := handoff && tc.uncertain; kept != want || (feedKinds(s, "conv1") == "task") != want {
					t.Errorf("handoff kept = %v, feed = %q; want card = %v", kept, feedKinds(s, "conv1"), want)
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

// /exit closes the agent: it hands it no work, so it makes no task.
func TestAgentSendTaskExitIsNoWork(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "/exit",
		"task": map[string]any{"title": "关掉"}}); err == nil {
		t.Fatal("/exit made a task")
	}
	if len(sentToAgent(f)) != 0 || len(s.todosOf(t.Context(), "*")) != 0 {
		t.Fatal("something went")
	}
}

// Passed on: an agent the handed one starts for the work (herdr persona_from) joins the same task, so its status and
// its agent's end come back to the main conversation's task.
func TestAgentSendTaskFollowsTheAgentItStarts(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001", "text": "把周报数据拉一下",
		"task": map[string]any{"title": "拉周报数据"}}); err != nil {
		t.Fatal(err)
	}
	id := onlyTodo(s).ID
	s.autoLinkTodos("dev", []proto.Session{{SessionID: "worker01", MachineID: "dev", Status: proto.StatusWorking,
		SpawnFrom: id + "@box/sec00001"}})
	todo := onlyTodo(s)
	if len(todo.Agents) != 2 || todo.Agents[1].SessionID != "worker01" || todo.Agents[1].Source != "spawned" {
		t.Fatalf("agents: %+v", todo.Agents)
	}
}

// replyTasks are the ways a reply's task comes: left out, null, and the zero values a runtime that fills in every field
// of a tool's schema sends (blank title, blank or no done_when, no check_in, each of them null).
var replyTasks = []string{``, `null`, `{}`, `{"title":""}`, `{"title":"","done_when":[]}`,
	`{"title":"  ","done_when":[]}`, `{"title":"","done_when":[""," "]}`,
	`{"title":null,"done_when":null}`}

// handOffTasks stay a hand-off: a real value in title, done_when or check_in, and anything that is not an object
// of only those keys (another type, a field of the wrong type, a key the task has not, such as a misspelled title), so
// that a malformed task is never sent as an untracked reply.
var handOffTasks = []string{`{"title":"Weekly numbers"}`, `{"done_when":["the sheet link is posted"]}`, `{"check_in":"30m"}`,
	`"Weekly numbers"`, `""`, `[]`, `true`, `0`, `{"title":123}`, `{"done_when":"a PR"}`, `{"check_in":30}`,
	`{"titel":"Weekly numbers"}`, `{"title":"","done_when":[],"note":""}`}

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

// The schema the assistant's conversations get asks for no task (#3386): task is not required, may be null, requires
// none of its fields and has no others than the ones the handler reads (sendTask, givenTask).
func TestAgentSendSchemaLeavesTaskOptional(t *testing.T) {
	s, _ := newQuietService(t)
	i := slices.IndexFunc(s.Tools(t.Context()), func(tool proto.Tool) bool { return tool.Name == "agent_send" })
	if i < 0 {
		t.Fatal("no agent_send")
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties struct {
			Task struct {
				Type                 []string                   `json:"type"`
				Required             []string                   `json:"required"`
				AdditionalProperties *bool                      `json:"additionalProperties"`
				Properties           map[string]json.RawMessage `json:"properties"`
			} `json:"task"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(s.Tools(t.Context())[i].InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	task := schema.Properties.Task
	if !slices.Equal(schema.Required, []string{"session_id"}) || !slices.Equal(task.Type, []string{"object", "null"}) ||
		len(task.Required) != 0 || task.AdditionalProperties == nil || *task.AdditionalProperties {
		t.Fatalf("schema: required %q, task %+v", schema.Required, task)
	}
	var fields []string
	for f := range reflect.TypeFor[sendTask]().Fields() {
		fields = append(fields, f.Tag.Get("json"))
	}
	if keys := slices.Sorted(maps.Keys(task.Properties)); !slices.Equal(keys, slices.Sorted(slices.Values(fields))) {
		t.Fatalf("task properties %q, sendTask %q", keys, fields)
	}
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
				assertAssignmentReceipt(t, res, "", "delivered")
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

// Any real value in title, done_when or check_in makes it a hand-off, and so does anything that is not an object
// of only those keys, with a hand-off's refusals (each before anything is sent, the tasks unchanged): the user's own
// todo stays theirs and another conversation's task stays that conversation's. A side conversation may hand out too,
// with main supervising (#5732).
func TestAgentSendTaskWithAnyFieldIsAHandOff(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	sessions := []proto.Session{boxAgent("peer0001"), boxAgent("user0001")}
	for i := range handOffTasks {
		sessions = append(sessions, boxAgent(fmt.Sprintf("free%04d", i)))
	}
	f.setSessions("box", sessions...)
	theirs := onBoxTask(t, s, "peer0001", "conv2", false, "peer criteria")
	own := onBoxTask(t, s, "user0001", "", false)
	before := taskLedger(t, s, "conv1", "conv2")
	for i, task := range handOffTasks {
		free := fmt.Sprintf("free%04d", i)
		for _, c := range []struct{ self, sid, err string }{
			{"conv1", "peer0001", fmt.Sprintf("peer0001 works for task %q (%s) of another conversation", theirs.Title, theirs.ID)},
			{"conv1", "user0001", fmt.Sprintf("user0001 is on the user's own todo %q (%s)", own.Title, own.ID)},
		} {
			if res, err := s.runTool(ctx, "server", c.self, "agent_send", sendArgs(c.sid, "Pull the weekly numbers", task)); err == nil ||
				!strings.Contains(err.Error(), c.err) || !strings.Contains(err.Error(), "nothing was sent") {
				t.Fatalf("%s from %s to %s: %q %v", task, c.self, c.sid, res, err)
			}
		}
		if sent := sentToAgent(f); len(sent) != i {
			t.Fatalf("%s: a refused hand-off was sent: %q", task, sent)
		}
		if after := taskLedger(t, s, "conv1", "conv2"); after != before {
			t.Fatalf("%s: a refused hand-off changed the tasks:\n%s\nwas\n%s", task, after, before)
		}

		res, err := s.runToolResult(ctx, "server", "conv1", "agent_send", sendArgs(free, "Pull the weekly numbers", task))
		todo, ok := s.openTodoOfAgent("box", free)
		if err != nil || !ok || todo.Origin != "conv1" || todo.Supervision == nil || todo.Supervision.Supervisor != "conv1" {
			t.Fatalf("%s: %q %v, %+v", task, resultText(res), err, todo)
		}
		if want := fmt.Sprintf("Sent to %s on box. It is now your task %s (done_when: %s), its card is in the conversation: you get a "+
			"supervision message (📋) when it needs you, and close it with task_review. Standalone task.", free, s.todoLine(todo, s.location(ctx)),
			criteriaCount(todo.Supervision)); resultText(res) != want || strings.Contains(resultText(res), "the sheet link is posted") {
			t.Fatalf("%s: receipt %q, want %q", task, resultText(res), want)
		}
		if sent := sentToAgent(f); len(sent) != i+1 || sent[i] != withCriteria("Pull the weekly numbers", todo.Supervision.DoneWhen...) {
			t.Fatalf("%s: sent %q", task, sent)
		}
		before = taskLedger(t, s, "conv1", "conv2")
	}
	if v := onlyOpen(t, s, "free0002").Supervision; v.NextCheckAt == nil || time.Until(*v.NextCheckAt) < 29*time.Minute {
		t.Fatalf("next check: %+v", v)
	}
	if v := onlyOpen(t, s, "free0001").Supervision; !slices.Equal(v.DoneWhen, []string{"the sheet link is posted"}) {
		t.Fatalf("done_when: %+v", v)
	}
	if got := onlyOpen(t, s, "free0000").Title; got != "Weekly numbers" {
		t.Fatalf("title %q", got)
	}
}

// onlyOpen is the open todo agent sid of box is on.
func onlyOpen(t *testing.T, s *Service, sid string) Todo {
	t.Helper()
	todo, ok := s.openTodoOfAgent("box", sid)
	if !ok || todo.Supervision == nil {
		t.Fatalf("%s: no supervised task: %+v", sid, todo)
	}
	return todo
}

// A reply to an Agent in the same health space still asks on the phone before it goes (an empty task is no reason to refuse it):
// declined, nothing is sent and the receipt says so; allowed, it goes, and neither makes a task or a feed line.
func TestAgentSendEmptyTaskAsksBeforeItGoes(t *testing.T) {
	f := spaceHub()
	f.sessions["server"] = append(f.sessions["server"], proto.Session{SessionID: "code-0000-0000", Cwd: "/home/me/.persona/tracks/qa-private/work", Agent: "claude",
		Status: proto.StatusIdle, Title: "app"})
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-0000-0000" })
	args := `{"session_id":"code-0000-0000","text":"Chart my sleep","task":{"title":"","done_when":[]}}`
	answerOutbound(t, s, "sleep-000-0000", "agent_send", "Chart my sleep", false)
	if out, isErr := spaceTool(t, s, "sleep-000-0000", "agent_send", args); isErr ||
		!strings.Contains(out, "The user declined on the phone: nothing was sent to that agent.") || len(sentToAgent(f)) != 0 {
		t.Fatalf("declined: %s, sent %q", out, sentToAgent(f))
	}
	answerOutbound(t, s, "sleep-000-0000", "agent_send", "Chart my sleep", true)
	if out, isErr := spaceTool(t, s, "sleep-000-0000", "agent_send", args); isErr || !strings.Contains(out, "Sent to app on ") ||
		len(sentToAgent(f)) != 1 || sentToAgent(f)[0] != "Chart my sleep" {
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

// The check is made again once the phone answered (#3537): an agent that became another conversation's task while the
// user was asked is not closed by an approved /exit, nor sent it wrapped as a side conversation, from agent_send or as
// interrupt's text.
func TestAgentSendExitRecheckedAfterThePhone(t *testing.T) {
	for _, tc := range []struct{ name, tool, args string }{
		{"send", "agent_send", `{"session_id":"code-0000-0000","text":"/exit"}`},
		{"interrupt", "agent_send", `{"session_id":"code-0000-0000","text":"/exit","interrupt":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := spaceHub()
			f.sessions["server"] = append(f.sessions["server"], proto.Session{SessionID: "code-0000-0000", Cwd: "/home/me/.persona/tracks/qa-private/work",
				Agent: "claude", Status: proto.StatusIdle, Title: "app"})
			s := newTestService(t, f)
			setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-0000-0000" })
			ctx := t.Context()
			done := make(chan struct{})
			var out string
			var isErr bool
			go func() {
				defer close(done)
				out, isErr = spaceTool(t, s, "sleep-000-0000", tc.tool, tc.args)
			}()
			var qs []proto.Interaction
			waitFor(t, "the card on the phone", func() bool { qs = s.pendingQuestions(); return len(qs) > 0 })
			if len(qs) != 1 {
				t.Fatalf("no card on the phone: %+v", qs)
			}
			// While the phone is asked, the main conversation takes the agent under its supervision.
			todo, err := s.createTodo(ctx, "Chart the app", "notes", "main-0000-0000", "")
			if err != nil {
				t.Fatal(err)
			}
			s.superviseTodo(ctx, todo.ID, "main-0000-0000", []string{"a chart"}, 30)
			if err := s.linkTodoAgent(ctx, todo.ID, "server", "code-0000-0000", todo.Title, "/home/me/.persona/tracks/qa-private/work", "claude"); err != nil {
				t.Fatal(err)
			}
			allow := true
			raw, _ := json.Marshal(proto.Resolution{Allow: &allow})
			if _, err := s.Action(ctx, Action{Op: "answer", InteractionID: qs[0].ID, Answer: raw}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("no answer after the phone")
			}
			if !isErr || !strings.Contains(out, "asks to close the agent that task runs on") || len(sentToAgent(f)) != 0 ||
				len(f.interrupted()) != 0 {
				t.Fatalf("%s, sent %q, interrupted %v", out, sentToAgent(f), f.interrupted())
			}
		})
	}
}

// The main conversation acts for the owner: an Agent it hands the owner's own open to-do (todo_create's, task.todo_id
// with done_when) joins that to-do, which becomes the main conversation's supervised task with its id, title and
// notes kept; and a new task may name the owner's to-do as its request (part_of). Another conversation, a claim without
// done_when and an owner's to-do an Agent already works on are refused with nothing sent or changed.
func TestMainConversationTakesTheOwnersOwnTodoForAnAgent(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	f.setSessions("box", boxAgent("sec00001"), boxAgent("sec00002"), boxAgent("sec00003"))
	plain, err := s.newTodo(ctx, "Tool contract v3", "track the rollout", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(conv, sid string, task map[string]any) error {
		_, err := runJSON(t, s, conv, "agent_send", map[string]any{"session_id": sid, "text": "carry the RFC through", "task": task})
		return err
	}
	for _, c := range []struct {
		name, conv string
		task       map[string]any
		want       string
	}{
		{"another conversation", "conv2", map[string]any{"title": "v3", "todo_id": plain.ID, "done_when": []string{"merged"}}, "not supervised from here"},
		{"no done_when", "conv1", map[string]any{"title": "v3", "todo_id": plain.ID}, "give done_when"},
	} {
		if err := claim(c.conv, "sec00001", c.task); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if cur := todoNow(s, plain.ID); cur.Origin != "" || cur.Supervision != nil || len(cur.Agents) != 0 || len(deliveredTo(f, "sec00001")) != 0 {
			t.Fatalf("%s changed the owner's to-do: %+v", c.name, cur)
		}
	}
	if err := claim("conv1", "sec00001", map[string]any{"title": "v3", "todo_id": plain.ID, "done_when": []string{"merged and deployed"}}); err != nil {
		t.Fatal(err)
	}
	cur := todoNow(s, plain.ID)
	if cur.Origin != "conv1" || cur.Supervision == nil || cur.Supervision.Supervisor != "conv1" ||
		!slices.Equal(cur.Supervision.DoneWhen, []string{"merged and deployed"}) || cur.Title != "Tool contract v3" || cur.Notes != "track the rollout" ||
		len(todoWorkingMembers(cur)) != 1 || cur.Agents[0].SessionID != "sec00001" {
		t.Fatalf("claimed to-do: %+v", cur)
	}
	if got := deliveredTo(f, "sec00001"); len(got) != 1 || !strings.HasSuffix(got[0], "carry the RFC through") {
		t.Fatalf("what the Agent was told: %q", got)
	}
	// part_of: a new task of the main conversation is filed under the owner's own request.
	request, err := s.newTodo(ctx, "Release", "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim("conv2", "sec00002", map[string]any{"title": "notes", "part_of": request.ID, "done_when": []string{"written"}}); err == nil ||
		!strings.Contains(err.Error(), "not a task this conversation opened or supervises") {
		t.Fatalf("part_of from another conversation: %v", err)
	}
	if got := deliveredTo(f, "sec00002"); len(got) != 0 {
		t.Fatalf("denied parent sent work: %q", got)
	}
	if err := claim("conv1", "sec00002", map[string]any{"title": "notes", "part_of": request.ID, "done_when": []string{"written"}}); err != nil {
		t.Fatal(err)
	}
	if piece, ok := s.openTodoOfAgent("box", "sec00002"); !ok || piece.PartOf != request.ID || piece.Origin != "conv1" || todoNow(s, request.ID).Origin != "" {
		t.Fatalf("piece %+v of %+v", piece, todoNow(s, request.ID))
	}
	// An owner's to-do an Agent already works on stays theirs.
	busy, err := s.newTodo(ctx, "Mine", "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, busy.ID, "box", "sec00003", "mine", "/code", "claude", "", "manual", ""); err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", boxAgent("sec00001"), boxAgent("sec00002"), boxAgent("sec00003"), boxAgent("sec00004"))
	if err := claim("conv1", "sec00004", map[string]any{"title": "x", "todo_id": busy.ID, "done_when": []string{"y"}}); err == nil ||
		!strings.Contains(err.Error(), "stays theirs") {
		t.Fatalf("a worked-on owner's to-do: %v", err)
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
	reply, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": c.SessionID, "text": "after this turn",
		"task": map[string]any{"title": "Verify the report"}})
	if err != nil || !strings.Contains(resultText(reply), "Queued for ") || !strings.Contains(resultText(reply), "once what it is doing now ends") {
		t.Fatalf("agent_send queue reply = %+v, %v", reply, err)
	}
	receipt := workReceipt(t, "agent_send", reply)
	if inputID == "" || receipt.InputID != inputID || receipt.MachineID != "box" || receipt.SessionID != c.SessionID {
		t.Fatalf("receipt did not address the exact queued input: %+v", receipt)
	}
	assertAssignmentReceipt(t, reply, onlyTodo(s).ID, "waiting")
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
	assertAssignmentReceipt(t, reply, "", "waiting")
}

func TestAgentSendTaskReceiptUsesDesktopInputEvidence(t *testing.T) {
	for _, state := range []string{proto.InputVisible, proto.InputAccepted, proto.InputUnconfirmed, proto.InputHeld, proto.InputExpired} {
		t.Run(state, func(t *testing.T) {
			s, f := newQuietService(t)
			c := boxAgent("desktop-fixture")
			c.SourceKind, c.Capabilities = proto.SourceClaudeDesktop, &proto.SessionCapabilities{Read: true, Send: true}
			f.setSessions("box", c)
			f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) {
				return agentSendReply{OK: true, Input: proto.InputReceipt{State: state}}, nil
			})
			reply, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": c.SessionID, "text": "Review the result",
				"task": map[string]any{"title": "Verify the report"}})
			if err != nil {
				t.Fatal(err)
			}
			id, feed := "", ""
			if state == proto.InputVisible || state == proto.InputAccepted {
				id, feed = onlyTodo(s).ID, "task,routed"
			}
			assertAssignmentReceipt(t, reply, id, state)
			if want := map[string]string{proto.InputHeld: proto.InputReasonPermission, proto.InputExpired: proto.InputReasonExpired}[state]; workReceipt(t, "agent_send", reply).Reason != want {
				t.Fatalf("%s receipt reason: %s, want %q", state, reply.StructuredContent, want)
			}
			if got := feedKinds(s, "conv1"); got != feed {
				t.Fatalf("feed = %q, want %q", got, feed)
			}
		})
	}
}

func TestAgentSendTaskRejectsBeforeDispatchAndSendsOneCorrection(t *testing.T) {
	s, f := newQuietService(t)
	secretary(f)
	task := map[string]any{"title": "Verify"}
	args := map[string]any{"session_id": "sec00001", "text": "Check the result", "task": task}
	for _, tc := range []struct {
		items []string
		want  string
	}{
		{[]string{"one", strings.Repeat("界", 4097)}, "task.done_when[2]: at most 4096 characters (actual=4097 limit=4096 unit=runes written=false)"},
		{[]string{"a", "b", "c", "d", "e", "f", "g"}, "task.done_when: actual=7 limit=6 unit=items written=false"},
	} {
		task["done_when"] = tc.items
		if _, err := runJSON(t, s, "conv1", "agent_send", args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("wrong refusal: %v", err)
		}
		if len(sentToAgent(f)) != 0 || todoCount(s) != 0 {
			t.Fatal("invalid assignment had side effects")
		}
	}
	task["title"], task["done_when"] = strings.Repeat("t", 41), []string{strings.Repeat("界", 301), "b", "c", "d", "e", "f"}
	if _, err := runJSON(t, s, "conv1", "agent_send", args); err != nil {
		t.Fatal(err)
	}
	if len(sentToAgent(f)) != 1 || todoCount(s) != 1 || len(onlyTodo(s).Supervision.DoneWhen) != 6 {
		t.Fatal("correction did not dispatch exactly once")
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

// agent_send is idempotent for the to-do its Agent already works on: naming that to-do again by task.todo_id, with
// nothing else or with what it already holds (its title, criteria, mode), sends the text as a plain message (no
// criteria appended, no assignment in the receipt, no new to-do) and a check_in moves its next check. A value that
// would change what was agreed, and another open to-do, are refused before anything is sent or changed.
func TestAgentSendRepeatsTheAgentsOwnTodoAsAPlainMessage(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	f.setSessions("box", boxAgent("work0001"))
	todo := onBoxTask(t, s, "work0001", "conv1", false, "criteria one", "criteria two")
	other, err := s.createTodo(ctx, "Other work", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	before := taskLedger(t, s, "conv1")
	for _, c := range []struct {
		name string
		task map[string]any
		want string
	}{
		{"done_when", map[string]any{"todo_id": todo.ID, "done_when": []string{"criteria one"}}, "task.done_when differs"},
		{"done_when order", map[string]any{"todo_id": todo.ID, "done_when": []string{"criteria two", "criteria one"}}, "task.done_when differs"},
		{"title", map[string]any{"todo_id": todo.ID, "title": "Something else"}, "task.title"},
		{"part_of", map[string]any{"todo_id": todo.ID, "part_of": other.ID}, "task.part_of"},
		{"replace_leader", map[string]any{"todo_id": todo.ID, "replace_leader": "box/work0001"}, "task.replace_leader"},
		{"supervisor", map[string]any{"todo_id": todo.ID, "supervisor": true}, "task.supervisor conflicts"},
		{"bad check_in", map[string]any{"todo_id": todo.ID, "check_in": "whenever"}, "task.check_in"},
		{"another to-do", map[string]any{"todo_id": other.ID, "title": "Other work", "done_when": []string{"done"}}, "does not move to to-do " + other.ID},
	} {
		_, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "work0001", "text": "Keep going", "task": c.task})
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "nothing was sent") {
			t.Fatalf("%s: %v", c.name, err)
		}
		if sent := sentToAgent(f); len(sent) != 0 {
			t.Fatalf("%s: a refused send went: %q", c.name, sent)
		}
		if after := taskLedger(t, s, "conv1"); after != before {
			t.Fatalf("%s: a refused send changed the tasks:\n%s\nwas\n%s", c.name, after, before)
		}
	}

	conflict, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": "work0001", "text": "Keep going",
		"task": map[string]any{"todo_id": todo.ID, "supervisor": true}})
	if r := workReceipt(t, "agent_send", conflict); err == nil || r.ErrorCode != proto.WorkErrorSupervision ||
		!strings.Contains(r.Reason, "task.supervisor conflicts") || r.Delivery != "" || r.InputID != "" || r.TodoID != "" {
		t.Fatalf("a supervision conflict's receipt: %+v (%v)", r, err)
	}

	for i, task := range []map[string]any{
		{"todo_id": todo.ID},
		{"todo_id": " " + todo.ID + " ", "title": " Task of  work0001", "done_when": []string{"criteria one", "criteria two"}, "supervisor": false, "check_in": "3h"},
	} {
		res, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": "work0001", "text": "Keep going", "task": task})
		if err != nil || !strings.Contains(resultText(res), "plain message") || !strings.Contains(resultText(res), todo.ID) {
			t.Fatalf("repeat %d: %q %v", i, resultText(res), err)
		}
		assertAssignmentReceipt(t, res, "", "delivered")
		if sent := sentToAgent(f); len(sent) != i+1 || sent[i] != "Keep going" {
			t.Fatalf("repeat %d: sent %q", i, sent)
		}
		cur := todoNow(s, todo.ID)
		if todoCount(s) != 2 || cur.DoneAt != nil || cur.Title != todo.Title || !slices.Equal(cur.Supervision.DoneWhen, []string{"criteria one", "criteria two"}) ||
			len(todoWorkingMembers(cur)) != 1 {
			t.Fatalf("repeat %d changed the to-do: %+v", i, cur)
		}
		next := cur.Supervision.NextCheckAt
		if _, checkIn := task["check_in"]; !checkIn {
			if next != nil {
				t.Fatalf("repeat %d without check_in moved the check to %v", i, next)
			}
			continue
		}
		if next == nil || time.Until(*next) < 179*time.Minute || time.Until(*next) > 181*time.Minute || !strings.Contains(resultText(res), "next check is at") {
			t.Fatalf("repeat %d: next check %v, %q", i, next, resultText(res))
		}
	}
	if got := feedKinds(s, "conv1"); got != "routed,routed" {
		t.Fatalf("feed: %s", got)
	}
}
