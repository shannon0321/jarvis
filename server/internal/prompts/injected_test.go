package prompts

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// injectedFixtures is shared with the apps (web, Android, Apple read the same cases for their fallback):
//
//	UPDATE_GOLDEN=1 go test ./internal/prompts -run Injected
const injectedFixtures = "../../../spec/fixtures/injected/cases.json"

type injectedCase struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      string          `json:"source"`
	Input       injectedInput   `json:"input"`
	Expected    *proto.Injected `json:"expected"`
}

type injectedInput struct {
	Text        string  `json:"text"`
	ClientMsgID *string `json:"client_msg_id,omitempty"` // present for cases that classify a transcript item
	FullSize    int     `json:"full_size,omitempty"`
}

const legacyContext = "<persona-context>\nRows of the live snapshot that changed since the previous one (rows not listed are unchanged):\n- 现在：……\n</persona-context>"

func injectedCases() []injectedCase {
	due := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	c := func(name, desc, source, text string, want *proto.Injected) injectedCase {
		return injectedCase{Name: name, Description: desc, Source: source, Input: injectedInput{Text: text}, Expected: want}
	}
	item := func(name, desc, text, id string, want *proto.Injected) injectedCase {
		test := c(name, desc, "server/internal/prompts/injected.go", text, want)
		test.Input.ClientMsgID = &id
		return test
	}
	receipt := RenderDecisionAnswered(DecisionAnswered{ID: "odc_example", Question: "Ready?", Answer: "Yes"})
	stoppedReceipt := RenderDecisionAnswered(DecisionAnswered{ID: "odc_example", Question: "Ready?", Answer: "Yes", Todo: "todo_1", Last: "The build is ready."})
	batch := RenderDecisionResumedBatch([]DecisionBatchItem{
		{ID: "odc_0123456789ab", Question: "Ship on Friday?", Answer: "Yes, Friday", Note: "after 4pm freeze", Todo: "todo_1"},
		{ID: "odc_ba9876543210", Question: "Rollout plan?", Answer: "Roll out 5% first", Custom: true},
	})
	resumed := &proto.Injected{Kind: proto.InjectedSystem, State: "decision_resumed", Line: "关联的待办已有结果，任务接着做"}
	dispatch := &proto.Injected{Kind: proto.InjectedSystem, State: "decision", Line: "你已拍板，正在去办"}
	clarification := &proto.Injected{Kind: proto.InjectedSystem, State: "decision_clarification", Line: "你追问了待定事项，等待解释"}
	wakeup := RenderDecisionWake(DecisionResumeWake, "Continue with option B.")
	unmarkedWakeup, _ := BeforePersonaAuthorship(wakeup)
	clippedLegacy := item("decision_clipped_legacy_receipt", "A clipped historical receipt still matches its original delivery.",
		DecisionResumedMarker+"\ndecision=odc_example answer=Yes", "segment-once:dcr_example", resumed)
	clippedLegacy.Input.FullSize = len(receipt)
	clippedModern := item("decision_clipped_modern_receipt", "A preview retains the envelope even when the instructions were clipped.",
		legacyContext+"\n"+strings.TrimSuffix(wakeup, " with option B."), "opaque_delivery", resumed)
	clippedModern.Input.FullSize = len(legacyContext) + 1 + len(wakeup)
	agentCard := RenderAgentAnswer(AgentAnswer{Items: []AgentAnswerItem{{Question: "Ready?", Answer: "Yes"}}})
	wake := RenderConditionWake(ConditionWake{ID: "watch_example", State: "changed", Hash: "sample"})
	legacyWake, _ := BeforePersonaAuthorship(wake)
	condition := &proto.Injected{Kind: proto.InjectedSystem, State: "changed", Line: "等待条件已结束，已唤醒会话"}
	notice := "server/internal/prompts/assistant/task_notice.md"
	end := TaskEnded{Title: "Check export", ID: "todo_check", Verdict: "accepted", Link: "/todos/todo_check", Note: "Verified"}
	legacyEnd := render("assistant/task_ended", end)
	multiline := end
	multiline.Title = "Check\nexport"
	record := &proto.Injected{Kind: proto.InjectedSystem, State: "task_end", Line: "🔔 The task “Check export” that this conversation handed out was accepted and is finished: /todos/todo_check"}
	run := "server/internal/prompts/assistant/task_run.md"
	return []injectedCase{
		item("room_task_end", "An old room relay has a delivery receipt but no author block.",
			RoomAudience(legacyEnd, false), "segment-once:relay-0123456789abcdef01234567", record),
		item("room_multiline_end", "An edited title can span lines in a historical record.",
			RoomAudience(render("assistant/task_ended", multiline), false), "", record),
		item("room_task_cancelled", "Earlier cancelled tasks had no receipt or acceptance note.",
			render("assistant/task_ended", TaskEnded{Title: end.Title, ID: end.ID}), "",
			&proto.Injected{Kind: proto.InjectedSystem, State: "task_end", Line: "🔔 The task “Check export” that this conversation handed out was cancelled (todo_check)"}),
		item("room_owner_quote", "A private owner message can quote the same task notice.",
			RoomAudience(legacyEnd, true), "client-example", nil),
		item("room_owner_quote_expired", "A private quote remains the owner's after the echo expires.",
			legacyContext+"\n"+RoomAudience(legacyEnd, true), "", nil),
		item("room_protected_quote", "Explicit user authorship protects quoted notices without a receipt.",
			ProtectUserMessage(legacyEnd), "", nil),
		item("task_end", "A side conversation receives the record with explicit authorship.",
			RenderTaskEnded(end), "opaque_delivery", record),
		c("task_done", "任务做完的通知：只留标题、电脑和一句话。", notice,
			RenderTaskNotice(TaskNotice{Title: "README 去掉扩展列表", Machine: "公司电脑", State: "done", Text: "改好了，PR 在这里。"}),
			&proto.Injected{Kind: "task_notice", State: "done", Title: "README 去掉扩展列表", Machine: "公司电脑", Line: "任务「README 去掉扩展列表」做完了"}),
		c("task_needs", "任务在等用户：带着提问也只显示一句话。", notice,
			RenderTaskNotice(TaskNotice{Title: "升级依赖", Machine: "家里的 Mac", State: "needs", Ask: "- 要不要一起升级测试框架？（选项：要 / 不要）"}),
			&proto.Injected{Kind: "task_notice", State: "needs", Title: "升级依赖", Machine: "家里的 Mac", Line: "任务「升级依赖」在等你"}),
		c("task_interrupted_after_needs", "先等过用户、后被打断：以最后的状态为准。", notice,
			RenderTaskNotice(TaskNotice{Title: "修登录页", State: "interrupted", Earlier: []string{"等过用户"}, Text: "API Error: overloaded"}),
			&proto.Injected{Kind: "task_notice", State: "interrupted", Title: "修登录页", Line: "任务「修登录页」被打断了"}),
		c("task_done_reporting", "从 /agent 这类对话派出的任务做完：说法不同，也只显示一句话。", notice,
			RenderTaskNotice(TaskNotice{Title: "提 MR 修掉它", Machine: "公司电脑", State: "done", Text: "MR 提好了。", Reporting: true}),
			&proto.Injected{Kind: "task_notice", State: "done", Title: "提 MR 修掉它", Machine: "公司电脑", Line: "任务「提 MR 修掉它」做完了"}),
		c("task_failed", "任务没开起来，没有电脑名。", notice,
			RenderTaskNotice(TaskNotice{Title: "整理周报", State: "failed", Text: "rpc: connection closed"}),
			&proto.Injected{Kind: "task_notice", State: "failed", Title: "整理周报", Line: "任务「整理周报」没开起来"}),
		c("task_title_with_brackets", "标题里有括号和书名号也能取对。", notice,
			RenderTaskNotice(TaskNotice{Title: "改「设置（外观）」页", Machine: "公司电脑", State: "done"}),
			&proto.Injected{Kind: "task_notice", State: "done", Title: "改「设置（外观）」页", Machine: "公司电脑", Line: "任务「改「设置（外观）」页」做完了"}),
		c("followup_once_late", "晚到的一次性跟进：说明行不进 detail。", run,
			RenderTaskRun(TaskRun{Label: "看看 CI", Once: true, Late: "25 分钟", Due: due, Prompt: "看一下 CI 有没有过，过了就合并。"}),
			&proto.Injected{Kind: "followup", State: "once", Title: "看看 CI", Line: "跟进「看看 CI」到时间了", Detail: "看一下 CI 有没有过，过了就合并。"}),
		c("followup_daily", "每天的定时任务。", run,
			RenderTaskRun(TaskRun{Label: "早报", Due: due, Prompt: "整理今天的日程。\n\n再看看邮件。"}),
			&proto.Injected{Kind: "followup", State: "daily", Title: "早报", Line: "定时任务「早报」开始运行", Detail: "整理今天的日程。\n\n再看看邮件。"}),
		c("followup_interval_continued", "按间隔运行、接着自己的对话。", run,
			RenderTaskRun(TaskRun{Label: "盯部署", Interval: true, Every: "30 分钟", Due: due, Prompt: "看部署好了没有。", Continued: true}),
			&proto.Injected{Kind: "followup", State: "interval", Title: "盯部署", Line: "定时任务「盯部署」开始运行", Detail: "看部署好了没有。"}),
		c("followup_interval_push_asked", "只在它自己提醒时推送的任务：那句说明在首段，不进 detail（#2396）。", run,
			RenderTaskRun(TaskRun{Label: "新邮件", Interval: true, Every: "5 分钟", Due: due, Prompt: "看看邮箱有没有新邮件，有就告诉我。"}),
			&proto.Injected{Kind: "followup", State: "interval", Title: "新邮件", Line: "定时任务「新邮件」开始运行", Detail: "看看邮箱有没有新邮件，有就告诉我。"}),
		c("followup_wake", "叫醒等待中的 Agent。", "server/internal/prompts/agents/wake.md",
			RenderAgentWake(AgentWake{Attempt: 2, Wait: "CI 跑完", Then: "合并", Agent: "构建", AgentLine: "好了"}),
			&proto.Injected{Kind: "followup", State: "wake", Title: "CI 跑完", Line: "叫醒它看看「CI 跑完」好了没有"}),
		c("system_lost_tasks", "node 重启丢了后台任务：数出几个。", "schema/wire/envelope.schema.json",
			FormatPersonaEnvelope(proto.PersonaEnvelope{Channel: proto.EnvelopeChannelSystem, Kind: "lost_tasks", Args: map[string]string{"count": "2"}}, "Two background tasks stopped."),
			&proto.Injected{Kind: "system", State: "lost_tasks", Line: "node 重启过，2 个后台任务停了"}),
		c("supervision", "A supervision digest uses its envelope fields.", "server/internal/prompts/assistant/supervise.md",
			RenderSupervise(Supervise{Level: "info", Entries: []SuperviseEntry{{ID: "todo_1", Kind: "worker_stopped"}, {ID: "todo_2", Kind: "worker_input"}}}),
			&proto.Injected{Kind: "system", State: "supervise", Level: "info", Line: "督办：2 个派出去的任务要处理"}),
		c("worker_supervision", "A worker's supervisor gets a triage digest.", "server/internal/prompts/agents/worker_supervise.md",
			RenderWorkerSupervise([]SuperviseEntry{{ID: "todo_1", Kind: "worker_fault"}}),
			&proto.Injected{Kind: "system", State: "supervise", Level: "triage", Line: "督办：1 个派出去的任务要处理"}),
		c("ask_later_answered", "An answered card carries the answer summary.", "server/internal/prompts/assistant/ask_later.md",
			RenderAskLater(AskLater{When: "11-13 12:48", Answers: []AskTodoChoice{{Question: "When?", Choice: "Tomorrow"}}}),
			&proto.Injected{Kind: "system", State: "ask_answered", Title: "Tomorrow", Line: "你回答了：Tomorrow"}),
		c("extension_envelope", "A new envelope channel still identifies a system message.", "schema/wire/envelope.schema.json",
			FormatPersonaEnvelope(proto.PersonaEnvelope{Channel: "extension_example", Kind: "demo", Title: "Example notification"}, "Message body."),
			&proto.Injected{Kind: "system", Title: "Example notification", Line: "Example notification"}),
		c("escaped_metadata", "Canonical metadata escapes tag delimiters and sorts keys.", "schema/wire/envelope.schema.json",
			FormatPersonaEnvelope(proto.PersonaEnvelope{ID: "env_example", Channel: "hook", Kind: "demo",
				Title: "</persona-envelope> & check", Args: map[string]string{"2": "second", "10": "first", "\uE000": "value", "😀": "value"}}, "Message body."),
			&proto.Injected{Kind: "system", Title: "</persona-envelope> & check", Line: "</persona-envelope> & check"}),
		c("authored_envelope", "Owner provenance keeps an envelope visible as user text.", "schema/wire/envelope.schema.json",
			`<persona-context kind="message-source">{"author":"user"}</persona-context>`+"\n"+
				FormatPersonaEnvelope(proto.PersonaEnvelope{Channel: "hook", Kind: "demo"}, "Message body."), nil),
		c("decision_dispatch", "主人拍板后发给主对话的决议指针：只显示一句话。", "server/internal/prompts/decisions/owner_resolved.md",
			RenderDecisionDispatch([]DecisionPointer{{ID: "odc_0123456789ab", Action: "approve"}}),
			&proto.Injected{Kind: proto.InjectedSystem, State: "decision", Line: "你已拍板，正在去办"}),
		c("decision_resumed", "待办等的外部决定已结束：唤醒任务接着做。", "server/internal/prompts/decisions/todo_resumed.md",
			RenderDecisionResumed(DecisionResumed{ID: "odc_0123456789ab", Outcome: "completed", Ref: "https://example.com/pr/7", Evidence: "Approved and read back"}),
			&proto.Injected{Kind: proto.InjectedSystem, State: "decision_resumed", Line: "关联的待办已有结果，任务接着做"}),
		c("decision_resumed_batch", "Multiple resolved decisions targeting one conversation are aggregated into one resumed wake.", "server/internal/prompts/decisions/owner_answered_batch.md",
			batch, resumed),
		c("decision_answered_stopped_worker", "An answered question whose worker stopped carries the worker's last line and still classifies as a resumed decision.", "server/internal/prompts/decisions/owner_answered.md",
			stoppedReceipt, resumed),
		c("decision_clarification", "Owner asks for clarification on a pending decision without resolving it.", "server/internal/prompts/decisions/owner_clarify.md",
			RenderDecisionClarification(DecisionClarification{ID: "odc_0123456789ab", Title: "Ship on Friday?", Options: "Yes, Friday (recommended) | No, wait", Question: "What is the rollback plan?", Todo: "todo_1"}),
			&proto.Injected{Kind: proto.InjectedSystem, State: "decision_clarification", Line: "你追问了待定事项，等待解释"}),
		item("decision_direct_receipt", "Direct delivery carries Persona authorship with no client ID.",
			wakeup, "", resumed),
		item("decision_replayed_receipt", "A handoff checkpoint and an unrelated delivery ID preserve Persona authorship.",
			legacyContext+"\n"+wakeup, "segment-once:opaque_delivery", resumed),
		item("decision_structured_dispatch", "The dispatch kind is independent of the original English instructions.",
			RenderDecisionWake(DecisionDispatchWake, "Option B was chosen."), "opaque_delivery", dispatch),
		item("decision_structured_clarification", "A question retains its own kind with a changed body.",
			RenderDecisionWake(DecisionClarifyWake, "Explain the recovery plan."), "opaque_delivery", clarification),
		clippedModern,
		clippedLegacy,
		item("decision_authored_pre_envelope", "A pre-envelope receipt uses the historical instructions and its saved author.",
			PersonaAuthoredText(receipt), "opaque_delivery", resumed),
		item("decision_legacy_receipt", "A historical checkpoint and the matching historical delivery ID still work.",
			legacyContext+"\n"+receipt, "segment-once:dcr_odc_example_1", resumed),
		item("decision_legacy_receipt_before_handoff", "A historical native delivery ID also works without a checkpoint.",
			receipt, "dcr_odc_example_1", resumed),
		item("decision_legacy_batch", "A batch receipt with the historical batch ID remains visible.",
			batch, "segment-once:dcrb_example", resumed),
		item("decision_quoted_receipt", "The owner's source block prevents nested Persona authorship.",
			ProtectUserMessage(wakeup), "segment-once:dcr_odc_example_1", nil),
		item("decision_unattributed_envelope", "An envelope alone cannot establish the author of a decision wake.",
			unmarkedWakeup, "", nil),
		item("decision_state_on_extension_notice", "A state from an extension does not select a Persona action.",
			FormatPersonaEnvelope(proto.PersonaEnvelope{Channel: "hook", Kind: "demo", State: "decision_resumed"}, "Example notice."),
			"", &proto.Injected{Kind: proto.InjectedSystem, Line: "Persona"}),
		item("decision_in_a2a_message", "A peer quoting the complete wake keeps its conversation provenance.",
			RenderA2AMessage(A2AMessage{ID: "persona-a2a-example", Title: "Builder", Machine: "box", Session: "sess-1", Text: wakeup}),
			"persona-a2a-example", nil),
		item("card_action_in_a2a_message", "A peer quoting a view action keeps its visible exchange.",
			RenderA2AMessage(A2AMessage{ID: "persona-a2a-card", Title: "Builder", Machine: "box", Session: "sess-1",
				Text: "Sample card action:\n<persona-action view=\"sample\" action=\"choose\">{\"values\":{}}</persona-action>"}),
			"persona-a2a-card", nil),
		item("card_action_receipt", "A synthetic answer carries its own kind across replay.",
			legacyContext+"\n"+agentCard, "opaque_delivery", &proto.Injected{Kind: proto.InjectedSystem, State: "ask_answered", Line: "Persona"}),
		item("worker_supervision_receipt", "A worker supervisor digest keeps its classification after the delivery ID changes.",
			legacyContext+"\n"+RenderWorkerSupervise([]SuperviseEntry{{ID: "todo_1", Kind: "worker_fault"}}), "opaque_delivery",
			&proto.Injected{Kind: "system", State: "supervise", Level: "triage", Line: "督办：1 个派出去的任务要处理"}),
		item("decision_unrelated_delivery_id", "Unmarked text with a different delivery type remains ordinary.",
			receipt, "segment-once:dcd_example", nil),
		item("decision_batch_id_on_single_receipt", "A historical batch ID cannot mark a single receipt.",
			receipt, "segment-once:dcrb_example", nil),
		item("decision_incomplete_legacy_receipt", "An incomplete historical receipt is ordinary text.",
			DecisionResumedMarker+"\ndecision=odc_example answer=Yes\nThe owner answered", "dcr_odc_example_1", nil),
		item("condition_with_unrelated_delivery_id", "The watch's identity and the current delivery ID are independent.",
			wake, "opaque_delivery", condition),
		item("condition_legacy_delivery_id", "The original canonical watch envelope remains readable.",
			legacyWake, "watch_example", condition),
		item("condition_quoted_wake", "The owner's source block protects a pasted condition envelope.",
			ProtectUserMessage(wake), "watch_example", nil),
		c("peer_task_update", "An external collaborator's report on a delegated task: one line, the task to read.", "server/internal/prompts/peers/task_update.md",
			RenderPeerTaskUpdate(PeerTaskUpdate{ID: "xa2a_0123456789ab", Peer: "helper", State: "completed", Intent: "send_message", Summary: "Sent the reminder."}),
			&proto.Injected{Kind: proto.InjectedSystem, State: "peer_task", Line: "外部协作方回报了委托任务的进展"}),
		c("a2a_peer_message", "A peer Agent's message keeps its sender's words: its a2a envelope is no notice.", "server/internal/prompts/agents/a2a_message.md",
			RenderA2AMessage(A2AMessage{ID: "persona-a2a-msg-0001", Title: "Builder", Machine: "box", Session: "sess-0001", Text: "The build is green."}), nil),
		c("duplicate_metadata", "Duplicate fields are not canonical.", "schema/wire/envelope.schema.json",
			`<persona-envelope>{"v":1,"id":"env_1","id":"env_2","channel":"hook","kind":"demo"}</persona-envelope>`+"\nBody.", nil),
		c("snapshot_before", "前面带着实时快照块的也认。", notice,
			legacyContext+"\n"+RenderTaskNotice(TaskNotice{Title: "跑测试", State: "done"}),
			&proto.Injected{Kind: "task_notice", State: "done", Title: "跑测试", Line: "任务「跑测试」做完了"}),
		c("snapshot_before_persona", "旧名字 <persona-context> 的快照块也认（历史消息、旧 node，#3182）。", notice,
			"<persona-context>\n实时快照：……\n</persona-context>\n"+RenderTaskNotice(TaskNotice{Title: "跑测试", State: "done"}),
			&proto.Injected{Kind: "task_notice", State: "done", Title: "跑测试", Line: "任务「跑测试」做完了"}),
		c("contexts_before_persona", "前面带着有属性的 <persona-context> 块的也认。", notice,
			`<persona-context kind="context" title="引用的消息" url="">`+"\n引用\n</persona-context>\n"+RenderTaskNotice(TaskNotice{Title: "跑测试", State: "done"}),
			&proto.Injected{Kind: "task_notice", State: "done", Title: "跑测试", Line: "任务「跑测试」做完了"}),
		c("user_bell_without_marker", "用户自己打的「🔔 任务…」没有通知的说明行：不认。", notice,
			"🔔 任务「买菜」做完了\n帮我记一下", nil),
		c("user_alarm_plain", "用户自己打的「⏰ 明天提醒我」：不认。", run, "⏰ 明天八点提醒我开会", nil),
		c("plain_text", "普通的话不认。", "AGENTS/protocol/protocol.md「Messages injected by Persona」", "帮我看看这个 PR", nil),
	}
}

func TestParseInjected(t *testing.T) {
	cases := injectedCases()
	for _, c := range cases {
		var got *proto.Injected
		if c.Input.ClientMsgID == nil {
			got = ParseInjected(c.Input.Text)
		} else {
			it := proto.Item{Role: "user", Kind: proto.KindText, Text: c.Input.Text, ClientMsgID: *c.Input.ClientMsgID, FullSize: c.Input.FullSize}
			got = TranscriptInjection(it)
			if visible := IsExchangeInput(it, func(s string) bool { return strings.TrimSpace(s) != "" }); visible != (c.Expected == nil || c.Expected.State == "supervise") {
				t.Errorf("%s: exchange visibility = %t", c.Name, visible)
			}
		}
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(c.Expected)
		if !bytes.Equal(g, w) {
			t.Errorf("%s: got %s, want %s", c.Name, g, w)
		}
	}
	// The shape every spec/fixtures domain has (AGENTS/fixtures/README.md "Fixture conventions").
	b, err := json.MarshalIndent(struct {
		Version int            `json:"version"`
		Cases   []injectedCase `json:"cases"`
	}{1, cases}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll(filepath.Dir(injectedFixtures), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(injectedFixtures, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	have, err := os.ReadFile(injectedFixtures)
	if err != nil {
		t.Fatalf("%v (UPDATE_GOLDEN=1 writes it)", err)
	}
	if !bytes.Equal(have, b) {
		t.Errorf("%s is out of date (UPDATE_GOLDEN=1 rewrites it)", injectedFixtures)
	}
}

func TestTaskNoticeProjectionUsesEnvelope(t *testing.T) {
	for _, s := range []string{"done", "needs", "interrupted", "failed"} {
		text := RenderTaskNotice(TaskNotice{TodoID: "todo_example", Title: "Example task", State: s, Ask: "Confirm the change."})
		enveloped, _ := BeforePersonaAuthorship(text)
		head, _, _ := strings.Cut(enveloped, "\n")
		it := proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: "segment-once:relay-example", Text: PersonaAuthoredText(head + "\nContinue.")}
		if in := TranscriptInjection(it); in == nil || in.TodoID != "todo_example" || in.State != s || in.Title != "Example task" {
			t.Errorf("task notice %s lost its source fields: %+v", s, in)
		}
	}
}

func TestSupervisionProjectionUsesPersistedSourceAndEnvelope(t *testing.T) {
	body := RenderSupervise(Supervise{Level: "user", Entries: []SuperviseEntry{{ID: "todo_example", Kind: "worker_stopped"}}})
	head, _, _ := strings.Cut(body, "\n")
	source := &proto.MessageSource{Kind: proto.SourceSupervision, TurnID: "relay-example"}
	it := proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: "segment-once:relay-example", Text: MessageSourceText(head+"\nReview the task.", source)}
	if in := TranscriptInjection(it); in == nil || in.State != "supervise" || in.Level != "user" {
		t.Fatalf("the digest lost its level: %+v", in)
	}
	if got := ItemSource(it); got == nil || *got != *source {
		t.Fatalf("the replayed digest lost its logical turn: %+v", got)
	}
	it.Text = ProtectUserMessage(it.Text)
	if TranscriptInjection(it) != nil {
		t.Fatal("the owner's quote became a supervision round")
	}
}

// The continue after a usage limit reset (#1710) is one line, as a wake is.
func TestParseInjectedLimitContinue(t *testing.T) {
	got := ParseInjected(RenderAgentLimitContinue(""))
	if got == nil || got.Kind != proto.InjectedFollowup || got.State != "limit_continue" || got.Line != "用量额度重置了，让它接着做" {
		t.Fatalf("ParseInjected = %+v", got)
	}
	if ParseInjected("⏰（Persona 叫你接着做）") != nil {
		t.Fatal("a bare head taken for the continue")
	}
}

// A follow-up (supervision) message (#3124) is a system line, read off its head and marker; a user's line that looks like its head is not.
func TestParseInjectedSupervisionLevels(t *testing.T) {
	for _, level := range []string{"info", "triage", "user"} {
		text := RenderSupervise(Supervise{Level: level, Entries: []SuperviseEntry{{ID: "todo_example", Title: "Example task", Kind: "worker_stopped"}}})
		if got := ParseInjected(text); got == nil || got.Level != level {
			t.Fatalf("level %s: %+v", level, got)
		}
	}
	legacy := "📋 督办：你派出去的任务有 1 个要你处理\n（这是 Persona 的督办消息，不是用户发的。）"
	if got := ParseInjected(legacy); got == nil || got.Level != "triage" {
		t.Fatalf("legacy default: %+v", got)
	}
}

func TestParseInjectedSupervise(t *testing.T) {
	text := RenderSupervise(Supervise{Entries: []SuperviseEntry{{ID: "todo_1", Title: "部署", Kind: "worker_input"}, {ID: "todo_2", Title: "修崩溃", Kind: "worker_stopped"}}})
	got := ParseInjected("<persona-context>快照</persona-context>\n" + text)
	if got == nil || got.Kind != proto.InjectedSystem || got.State != "supervise" || got.Line != "督办：2 个派出去的任务要处理" {
		t.Fatalf("ParseInjected = %+v", got)
	}
	if ParseInjected("📋 督办：你派出去的任务有 2 个要你处理\n我自己写的") != nil {
		t.Fatal("a user's text taken for a 督办 message")
	}
}

// An inbox note for a conversation an item was handed to (#1194) is a system line, read off its head and marker; a
// user's line that looks like its head is not.
func TestParseInjectedInboxHandoff(t *testing.T) {
	text := "<persona-inbox>{\"title\":\"改「报价（周五）」\"}</persona-inbox>\n示例用户驳回了你的建议。"
	got := ParseInjected(text)
	if got == nil || got.Kind != proto.InjectedSystem || got.State != "inbox" || got.Title != "改「报价（周五）」" ||
		got.Line != "收件箱「改「报价（周五）」」有了下文" {
		t.Fatalf("ParseInjected = %+v", got)
	}
	if ParseInjected("📥 收件箱事件「报价」有了下文\n我自己写的") != nil {
		t.Fatal("a user's text taken for an inbox note")
	}
}

func TestParseInjectedAskLater(t *testing.T) {
	q := "今晚几点提醒你？"
	long := strings.Repeat("长", 80)
	for _, c := range []struct {
		name         string
		later        AskLater
		state, title string
		line         string
	}{
		{"answered", AskLater{Questions: []string{q}, Answers: []AskTodoChoice{{Question: q, Choice: "到家时"}}},
			"ask_answered", "到家时", "你回答了：到家时"},
		{"some answered, one over two lines", AskLater{Questions: []string{"A？", "B → C？", "D？"}, Missing: true,
			Answers: []AskTodoChoice{{Question: "A？", Choice: "好"}, {Question: "B → C？", Choice: "第一行\n      第二行"}}},
			"ask_answered", "好 · 第一行 第二行", "你回答了：好 · 第一行 第二行"},
		{"a long answer", AskLater{Questions: []string{q}, Answers: []AskTodoChoice{{Question: q, Choice: long}}},
			"ask_answered", strings.Repeat("长", 59) + "…", "你回答了：" + strings.Repeat("长", 59) + "…"},
		{"expired", AskLater{Questions: []string{q}, Expired: "已经记成待办了。"}, "ask_expired", "", "问题到时间了，卡片上没有回答"},
		{"expired after the user wrote", AskLater{Questions: []string{q}, Spoke: true}, "ask_expired", "", "问题到时间了，卡片上没有回答"},
		{"closed", AskLater{Questions: []string{q}}, "ask_closed", "", "问题卡片关掉了，没有回答"},
	} {
		c.later.When = "11-13 12:48"
		got := ParseInjected(RenderAskLater(c.later))
		if got == nil || got.Kind != proto.InjectedSystem || got.State != c.state || got.Title != c.title || got.Line != c.line {
			t.Errorf("%s: ParseInjected = %+v", c.name, got)
		}
	}
	// Behind the turn's context, as the node sends it.
	if got := ParseInjected(legacyContext + "\n" + RenderAskLater(AskLater{When: "11-13 12:48", Questions: []string{q}})); got == nil || got.State != "ask_closed" {
		t.Errorf("behind a context: %+v", got)
	}
	if ParseInjected("🔔 你 11-13 12:48 用 ask_user 问过用户（wait: false，当时没有等回答）：\n- 我自己写的") != nil {
		t.Fatal("a user's text taken for an ask_later message")
	}
}

// The shared fixture holds what the templates render now (English). Transcripts keep the Chinese shapes the templates
// rendered before, and ParseInjected still reads them: each case below is the old text of one legacy shape.
func TestParseInjectedLegacyChineseShapes(t *testing.T) {
	// i18n-ignore: every input in this test is an exact legacy generated template.
	const noticeNote = "\n（这是 Persona 的任务通知，不是用户发的消息。这个任务是从主对话派出去的，用户设置了这类任务只在主对话里通知：手机不会为它另外推送，灵动岛上也没有，要靠你告诉用户。）\n\n你来决定要不要告诉用户、怎么说：一两句话说结果和接下来要用户做什么。"
	const askMarker = "（这是 Persona 的通知，不是用户在这里发的消息。）"
	const askHead = "🔔 你 11-13 12:48 用 ask_user 问过用户（wait: false，当时没有等回答）：\n- 今晚几点提醒你？\n\n"
	for _, c := range []struct {
		name, text string
		want       *proto.Injected
	}{
		{"task done with machine", "🔔 任务「README 去掉扩展列表」做完了（公司电脑）" + noticeNote,
			&proto.Injected{Kind: "task_notice", State: "done", Title: "README 去掉扩展列表", Machine: "公司电脑", Line: "任务「README 去掉扩展列表」做完了"}},
		{"task needs", "🔔 任务「升级依赖」在等用户（家里的 Mac）" + noticeNote,
			&proto.Injected{Kind: "task_notice", State: "needs", Title: "升级依赖", Machine: "家里的 Mac", Line: "任务「升级依赖」在等你"}},
		{"task interrupted", "🔔 任务「修登录页」被模型服务出错打断了\n（这期间它还等过用户，以这条为准。）" + noticeNote,
			&proto.Injected{Kind: "task_notice", State: "interrupted", Title: "修登录页", Line: "任务「修登录页」被打断了"}},
		{"task failed", "🔔 任务「整理周报」没开起来" + noticeNote,
			&proto.Injected{Kind: "task_notice", State: "failed", Title: "整理周报", Line: "任务「整理周报」没开起来"}},
		{"title with brackets", "🔔 任务「改「设置（外观）」页」做完了（公司电脑）" + noticeNote,
			&proto.Injected{Kind: "task_notice", State: "done", Title: "改「设置（外观）」页", Machine: "公司电脑", Line: "任务「改「设置（外观）」页」做完了"}},
		{"task notice behind a snapshot", "<persona-context>\n实时快照：……\n</persona-context>\n🔔 任务「跑测试」做完了" + noticeNote,
			&proto.Injected{Kind: "task_notice", State: "done", Title: "跑测试", Line: "任务「跑测试」做完了"}},
		{"follow-up once, late", "⏰ 看看 CI（你之前安排的跟进）\n（本该 11-05 09:00 运行，Persona 当时没在运行，晚了 25 分钟；看看还有没有必要按原计划做。）\n\n看一下 CI 有没有过，过了就合并。",
			&proto.Injected{Kind: "followup", State: "once", Title: "看看 CI", Line: "跟进「看看 CI」到时间了", Detail: "看一下 CI 有没有过，过了就合并。"}},
		{"scheduled task", "⏰ 早报（定时任务）\n\n整理今天的日程。\n\n再看看邮件。",
			&proto.Injected{Kind: "followup", State: "daily", Title: "早报", Line: "定时任务「早报」开始运行", Detail: "整理今天的日程。\n\n再看看邮件。"}},
		{"scheduled task with an interval", "⏰ 盯部署（定时任务，每 30 分钟）\n（又到时间了，还是这个任务自己的对话：前几次的结果都在上面，接着做，和上次比有变化的地方说清楚。）\n\n看部署好了没有。",
			&proto.Injected{Kind: "followup", State: "interval", Title: "盯部署", Line: "定时任务「盯部署」开始运行", Detail: "看部署好了没有。"}},
		{"wake", "⏰（Persona 叫醒你，第 2 次）你上一轮停下时说在等「CI 跑完」，等到以后要「合并」。\n现在自己查一下等的事好了没有。",
			&proto.Injected{Kind: "followup", State: "wake", Title: "CI 跑完", Line: "叫醒它看看「CI 跑完」好了没有"}},
		{"lost tasks", "⚠️ 运行你的 node 刚重启过（换了版本，或者这台电脑没有常驻 node、hub 重启连带停了它），这段对话里还在跑的后台任务 / 监控随进程一起停了：\n- npm test\n- 监控 CI\n还需要的就重新启动。",
			&proto.Injected{Kind: "system", State: "lost_tasks", Line: "node 重启过，2 个后台任务停了"}},
		{"supervision", "📋 督办：你派出去的任务有 2 个要你处理\n（这是 Persona 的督办消息，不是用户发的。）\n<persona-supervision level=\"user\" />",
			&proto.Injected{Kind: "system", State: "supervise", Level: "user", Line: "督办：2 个派出去的任务要处理"}},
		{"supervision with another attribute", "📋 Supervision: 2 of the tasks you handed out need you\n(This is a supervision message from Persona, not a message from the user.)\n<persona-supervision level=\"user\" note=\"x\" />",
			&proto.Injected{Kind: "system", State: "supervise", Level: "user", Line: "督办：2 个派出去的任务要处理"}},
		{"supervision without a level or batch", "📋 督办：你派出去的任务有 1 个要你处理\n（这是 Persona 的督办消息，不是用户发的。）",
			&proto.Injected{Kind: "system", State: "supervise", Level: "triage", Line: "督办：1 个派出去的任务要处理"}},
		{"ask later, answered", askHead + "用户在卡片上回答了：\n- 今晚几点提醒你？ → 到家时\n\n" + askMarker,
			&proto.Injected{Kind: "system", State: "ask_answered", Title: "到家时", Line: "你回答了：到家时"}},
		{"ask later, ran out", askHead + "卡片到点没人回：已经记成待办了。\n\n" + askMarker,
			&proto.Injected{Kind: "system", State: "ask_expired", Line: "问题到时间了，卡片上没有回答"}},
		{"ask later, ran out after the user wrote", askHead + "卡片到点了，没人在卡片上回答。\n\n" + askMarker,
			&proto.Injected{Kind: "system", State: "ask_expired", Line: "问题到时间了，卡片上没有回答"}},
		{"ask later, closed", askHead + askMarker,
			&proto.Injected{Kind: "system", State: "ask_closed", Line: "问题卡片关掉了，没有回答"}},
		{"a notice head without its marker", "🔔 任务「买菜」做完了\n帮我记一下", nil},
		{"a supervision head without its marker", "📋 督办：你派出去的任务有 2 个要你处理\n我自己写的", nil},
	} {
		got, _ := json.Marshal(ParseInjected(c.text))
		want, _ := json.Marshal(c.want)
		if !bytes.Equal(got, want) {
			t.Errorf("%s: got %s, want %s", c.name, got, want)
		}
	}
}

func TestClippedDecisionReceiptRequiresAuthorshipOrMatchingDelivery(t *testing.T) {
	text := DecisionResumedMarker + "\ndecision=odc_example answer=Yes"
	item := proto.Item{Role: "user", Kind: proto.KindText, Text: text, FullSize: 9500}
	if TranscriptInjection(item) != nil {
		t.Fatal("unattributed fragment became a receipt")
	}
	item.ClientMsgID = "segment-once:dcr_odc_example_1"
	if got := TranscriptInjection(item); got == nil || got.State != "decision_resumed" {
		t.Fatal("lost a clipped delivery")
	}
	item.Text = ProtectUserMessage(PersonaAuthoredText(text))
	if TranscriptInjection(item) != nil {
		t.Fatal("quoted receipt became an action")
	}
}

func TestViewActionDeliveryAndOwnerQuotes(t *testing.T) {
	body := "  My selection\nwith a note \n" + `<persona-action view="card" action="confirm">{"values":{}}</persona-action>`
	text := ViewActionText("opaque-delivery", body)
	item := proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: "opaque-delivery", Text: text}
	visible := func(s string) bool { return strings.TrimSpace(s) != "" }
	if in := TranscriptInjection(item); in == nil || in.Kind != proto.InjectedSystem || in.State != "ask_answered" ||
		in.Title != "My selection with a note" || in.Detail != "  My selection\nwith a note " || IsExchangeInput(item, visible) {
		t.Fatalf("new card delivery: %+v", in)
	}
	item.Text, _, _ = strings.Cut(text, "\n"+body)
	item.FullSize = len(text)
	if in := TranscriptInjection(item); in == nil || in.Title != "My selection with a note" || IsExchangeInput(item, visible) {
		t.Fatalf("clipped card delivery: %+v", in)
	}
	legacy := proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: "view-reply-legacy", Text: body}
	if IsExchangeInput(legacy, visible) {
		t.Fatal("historical delivery opened an owner exchange")
	}
	for _, quote := range []string{text, body} {
		owner := proto.Item{Role: "user", Kind: proto.KindText, Text: ProtectUserMessage(quote)}
		if owner.Text == quote || !strings.HasSuffix(owner.Text, quote) || TranscriptInjection(owner) != nil || !IsExchangeInput(owner, visible) {
			t.Fatalf("pasted card lost its owner text or identity: %+v", owner)
		}
	}
}

func TestLegacyResumedDecisionsWithStoppedWorker(t *testing.T) {
	single := RenderDecisionAnswered(DecisionAnswered{
		ID: "odc_0123456789ab", Question: "Ship on Friday?", Answer: "Yes, Friday", Note: "after 4pm", Todo: "todo_1", Last: "The build is ready.",
	})
	got := LegacyResumedDecisions(single)
	if len(got) != 1 || got[0].ID != "odc_0123456789ab" || got[0].Question != "Ship on Friday?" || got[0].Answer != "Yes, Friday" || got[0].Note != "after 4pm" || got[0].TodoID != "todo_1" {
		t.Fatalf("single: %+v", got)
	}
	batch := RenderDecisionResumedBatch([]DecisionBatchItem{
		{ID: "odc_0123456789ab", Question: "Ship on Friday?", Answer: "Yes, Friday", Todo: "todo_1", Last: "The build is ready."},
		{ID: "odc_ba9876543210", Question: "Rollout plan?", Answer: "5% first", Custom: true},
	})
	if bg := LegacyResumedDecisions(batch); len(bg) != 2 || bg[0].TodoID != "todo_1" || bg[1].ID != "odc_ba9876543210" {
		t.Fatalf("batch: %+v", bg)
	}
}
