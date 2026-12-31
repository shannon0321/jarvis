package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func questionServer(t *testing.T) (*appFixture, <-chan proto.Interaction, chan<- proto.Resolution) {
	return questionServerMode(t, proto.ModeDefault)
}

func questionServerMode(t *testing.T, mode string) (*appFixture, <-chan proto.Interaction, chan proto.Resolution) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	t.Cleanup(cancel)
	cards := make(chan proto.Interaction, 4)
	answers := make(chan proto.Resolution, 4)
	node, app := companionWithHost(t, ctx, "codex", func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		if method != "interaction.create" {
			return map[string]bool{"ok": true}, nil
		}
		var in struct{ Interaction proto.Interaction }
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		cards <- in.Interaction
		select {
		case res := <-answers:
			return res, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	deadline, _ := ctx.Deadline()
	if err := app.stream.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	go app.startedThread()
	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex", "permission_mode": mode}, &started)
	app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "active"}})
	return app, cards, answers
}

func nextQuestionCard(t *testing.T, cards <-chan proto.Interaction) proto.Interaction {
	t.Helper()
	select {
	case card := <-cards:
		return card
	case <-time.After(2 * time.Second):
		t.Fatal("missing interaction.create")
		return proto.Interaction{}
	}
}

func TestCompanionCorrelatesAsyncQuestionsAcrossTurnEnd(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"turn/steer", "turn/start"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			app, cards, answers := questionServer(t)
			app.onThread("item/completed", map[string]any{"turnId": "active", "item": map[string]string{"id": "prose", "type": "agentMessage", "text": "Which format?\n- CSV\n- JSON"}})
			item := map[string]any{"turnId": "active", "item": map[string]any{"type": "agentMessage", "id": "ask1", "text": "Choose a format", "delivery": "async", "questions": []any{map[string]any{"title": "Format?", "options": []string{"CSV", "JSON"}}, map[string]any{"title": "Name?", "options": nil}}}}
			app.onThread("item/completed", item)
			ix := nextQuestionCard(t, cards)
			if ix.Kind != proto.IxQuestion || ix.ToolName != proto.CodexAsyncQuestion || !ix.Resumable || len(ix.Questions) != 2 || ix.Questions[0].Options[1].Label != "JSON" {
				t.Fatalf("async card: %+v", ix)
			}
			if method == "turn/start" {
				app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "active", "status": "completed"}})
			}
			// A second frame proves the previous notification was read. Replaying
			// the question must not open a second card.
			app.onThread("item/completed", item)
			res := proto.Resolution{Answers: map[string]string{"Format?": "JSON", "Name?": "example"}}
			answers <- res
			msg := app.receive(method)
			var params struct {
				ThreadID, ExpectedTurnID, ClientUserMessageID string
				Input                                         []struct{ Text string }
			}
			if json.Unmarshal(msg.Params, &params) != nil || params.ThreadID != "thread-main" || params.ClientUserMessageID != ix.ID ||
				(method == "turn/steer") != (params.ExpectedTurnID == "active") || len(params.Input) != 1 || params.Input[0].Text != transcript.CodexQuestionReply("ask1", ix.Questions, res.Answers) || len(cards) != 0 {
				t.Fatalf("answer: %s", msg.Params)
			}
			app.answer(msg, map[string]any{"turn": map[string]string{"id": "next"}})
		})
	}
}

func TestCompanionProjectsNativeCardsAndRepliesByQuestionID(t *testing.T) {
	t.Parallel()
	app, cards, answers := questionServer(t)
	for _, blocking := range []bool{true, false} {
		app.write(map[string]any{"id": 42, "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": "thread-main", "turnId": "active", "itemId": "pick", "isBlocking": blocking, "questions": []any{
			map[string]any{"id": "lang", "header": "Choose", "question": "Language?", "isOther": true, "options": []any{map[string]string{"label": "Go", "description": "Default"}}},
		}}})
		ix := nextQuestionCard(t, cards)
		if ix.Kind != proto.IxQuestion || ix.ToolName != "request_user_input" || len(ix.Questions) != 1 || ix.Questions[0].Header != "Choose" || ix.Questions[0].Options[0].Description != "Default" {
			t.Fatalf("choice: %+v", ix)
		}
		answers <- proto.Resolution{Answers: map[string]string{"Language?": "Go"}, AnsweredBy: proto.AnsweredByAssistant}
		if reply := app.receive(""); string(reply.ID) != "42" || string(reply.Result) != "{\"answers\":{\"lang\":{\"answers\":[\"Go\"]}}}" {
			t.Fatalf("result: %s", reply.Result)
		}
	}
	app.write(map[string]any{"id": 43, "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": "thread-main", "turnId": "active", "itemId": "private", "questions": []any{map[string]any{"id": "entry", "question": "Private input?", "isSecret": true}}}})
	if ix := nextQuestionCard(t, cards); ix.Kind != proto.IxPermission || !ix.Secret || len(ix.Fields) != 1 || !ix.Fields[0].Secret || len(ix.Questions) != 0 {
		t.Fatalf("private field: %+v", ix)
	}
	answers <- proto.Resolution{Allow: new(true), Values: map[string]string{"entry": "sample"}}
	if reply := app.receive(""); !strings.Contains(string(reply.Result), "\"entry\":{\"answers\":[\"sample\"]}") {
		t.Fatalf("private result: %s", reply.Result)
	}
	for by, granted := range approvers {
		app.write(map[string]any{"id": 44, "method": "item/permissions/requestApproval", "params": map[string]any{"threadId": "thread-main", "turnId": "active", "itemId": "access", "permissions": map[string]any{"network": map[string]bool{"enabled": true}, "fileSystem": nil}}})
		if ix := nextQuestionCard(t, cards); ix.Kind != proto.IxPermission || !strings.Contains(string(ix.ToolInput), "network") {
			t.Fatalf("permission: %+v", ix)
		}
		answers <- proto.Resolution{Allow: new(true), AnsweredBy: by}
		reply := app.receive("")
		if strings.Contains(string(reply.Result), "network") != granted || strings.Contains(string(reply.Result), "fileSystem") || !strings.Contains(string(reply.Result), "\"scope\":\"turn\"") {
			t.Fatalf("unexpected grant from %q: %s", by, reply.Result)
		}
	}
}

func TestCompanionRejectsAmbiguousInputAndCannotVerifyForOwner(t *testing.T) {
	t.Parallel()
	app, _, _ := questionServer(t)
	app.write(map[string]any{"id": 23, "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": "thread-main", "itemId": "ask", "questions": []map[string]string{{"id": "one", "question": "First?"}, {"id": "one", "question": "Second?"}}}})
	if msg := app.receive(""); msg.Error == nil || msg.Error.Code != -32602 {
		t.Fatalf("duplicate id: %+v", msg)
	}
	app.write(map[string]any{"id": 24, "method": "mcpServer/elicitation/request", "params": map[string]any{"threadId": "thread-main", "serverName": "example", "mode": "openai/userVerification"}})
	if msg := app.receive(""); !strings.Contains(string(msg.Result), "decline") {
		t.Fatalf("verification: %+v", msg)
	}
}

func TestCodexApprovalChoicesAreNotDelegated(t *testing.T) {
	t.Parallel()
	app, cards, answers := questionServer(t)
	for _, by := range []string{proto.AnsweredByAssistant, ""} {
		app.write(map[string]any{"id": "approval", "method": "item/tool/requestUserInput", "params": map[string]any{
			"threadId": "thread-main", "itemId": "request", "questions": []any{map[string]any{"id": "mcp_tool_call_approval", "question": "Allow this tool?", "options": []any{map[string]string{"label": "Accept"}, map[string]string{"label": "Decline"}}}}}})
		ix := nextQuestionCard(t, cards)
		if ix.Reversible == nil || *ix.Reversible {
			t.Fatal("approval presented as a routine choice")
		}
		answers <- proto.Resolution{AnsweredBy: by, Answers: map[string]string{"Allow this tool?": "Accept"}}
		if reply := app.receive(""); strings.Contains(string(reply.Result), "Accept") != (by == "") {
			t.Fatalf("approval from %q: %s", by, reply.Result)
		}
	}
}

// approvers are who an Allow of an agent's own request may come from: the owner, or the main conversation for them (the
// manager lets no other conversation answer one). Nobody's default and no terminal's word is a yes.
var approvers = map[string]bool{"": true, proto.AnsweredByAssistant: true, proto.AnsweredByDefault: false, proto.AnsweredByTerminal: false}

func TestApprovalsTakeTheOwnersOrMainsDecision(t *testing.T) {
	t.Parallel()
	app, cards, answers := questionServer(t)
	for method, words := range map[string][2]string{"execCommandApproval": {"approved", "abort"}, "applyPatchApproval": {"approved", "abort"},
		"item/commandExecution/requestApproval": {"accept", "decline"}} {
		params := map[string]any{"conversationId": "thread-main", "callId": "one", "command": []string{"echo", "example"},
			"fileChanges": map[string]any{"example.txt": map[string]any{}}}
		if words[0] == "accept" {
			params = map[string]any{"threadId": "thread-main", "turnId": "active", "itemId": "run", "command": "echo example"}
		}
		for by, granted := range approvers {
			for _, allow := range []bool{true, false} {
				app.write(map[string]any{"id": "approval", "method": method, "params": params})
				if ix := nextQuestionCard(t, cards); ix.Kind != proto.IxPermission || !strings.Contains(string(ix.ToolInput), "example") {
					t.Fatalf("approval card: %+v", ix)
				}
				answers <- proto.Resolution{Allow: &allow, AnsweredBy: by}
				want := words[1]
				if allow && granted {
					want = words[0]
				}
				if reply := app.receive(""); !strings.Contains(string(reply.Result), `"`+want+`"`) {
					t.Fatalf("%s: allow=%v from %q: %s, want %s", method, allow, by, reply.Result, want)
				}
			}
		}
	}
}

func TestManagedCodexLaunchPrefersDecisionTools(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{Dialect: "codex"})
	args := strings.Join(r.launch(Profile{}, "/work", &proto.Session{SessionID: "session"}, "fixture").Args, " ")
	for _, word := range []string{"developer_instructions=", "features.default_mode_request_user_input=true", "request_user_input", "report_to_supervisor", "Never wait on Markdown options alone"} {
		if !strings.Contains(args, word) {
			t.Errorf("missing %q", word)
		}
	}
}

func TestFullAccessApprovesToolsButLeavesQuestionsOpen(t *testing.T) {
	t.Parallel()
	app, cards, answers := questionServerMode(t, proto.ModeBypass)
	for _, tc := range []struct{ method, params, want string }{
		{"item/commandExecution/requestApproval", `{"itemId":"run","command":"pwd"}`, "accept"},
		{"item/tool/requestUserInput", `{"itemId":"search","questions":[{"id":"mcp_tool_call_approval","question":"Run knowledge_search?","options":[{"label":"Accept"},{"label":"Decline"}]}]}`, "Accept"},
		{"mcpServer/elicitation/request", `{"itemId":"mcp","serverName":"persona","_meta":{"codex_approval_kind":"mcp_tool_call","tool_params":{"name":"knowledge_search"}}}`, "accept"},
	} {
		var params map[string]any
		if err := json.Unmarshal([]byte(tc.params), &params); err != nil {
			t.Fatal(err)
		}
		params["threadId"], params["turnId"] = "thread-main", "active"
		answers <- proto.Resolution{Dismiss: true}
		app.write(map[string]any{"id": tc.method, "method": tc.method, "params": params})
		if reply := app.receive(""); !strings.Contains(string(reply.Result), tc.want) || len(cards) != 0 {
			t.Fatalf("%s: result %s, cards %d", tc.method, reply.Result, len(cards))
		}
		<-answers
	}
	app.write(map[string]any{"id": "question", "method": "item/tool/requestUserInput", "params": map[string]any{
		"threadId": "thread-main", "itemId": "choice", "questions": []any{map[string]any{"id": "format", "question": "Which format?"}}}})
	if ix := nextQuestionCard(t, cards); ix.Kind != proto.IxQuestion {
		t.Fatalf("question became %s", ix.Kind)
	}
	answers <- proto.Resolution{Answers: map[string]string{"Which format?": "CSV"}}
	if reply := app.receive(""); !strings.Contains(string(reply.Result), "CSV") {
		t.Fatal(string(reply.Result))
	}
}

func TestUnattendedReadOnlyDeclinesEscalation(t *testing.T) {
	t.Parallel()
	app, cards, answers := questionServerMode(t, harnesspolicy.ModeReadOnly)
	app.event("thread/started", map[string]any{"thread": map[string]string{"id": "child", "parentThreadId": "thread-main"}})
	for _, thread := range []string{"thread-main", "child"} {
		answers <- proto.Resolution{}
		app.write(map[string]any{"id": "approval", "method": "item/commandExecution/requestApproval", "params": map[string]string{
			"threadId": thread, "turnId": "active", "itemId": "run", "command": "/bin/bash -lc 'cat SKILL.md'",
		}})
		reply := app.receive("")
		if len(cards) != 0 || !strings.Contains(string(reply.Result), `"decline"`) {
			t.Fatalf("%s escalation: %d cards, reply %s", thread, len(cards), reply.Result)
		}
		<-answers
	}
}
