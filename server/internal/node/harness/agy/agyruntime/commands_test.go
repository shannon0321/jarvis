package agyruntime

import (
	"strings"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCommandCatalogFollowsACPAndDeliversSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		for _, name := range []string{"review", "design"} {
			agent.update(t, map[string]any{"sessionUpdate": acp.UpdateCommands, "availableCommands": []any{map[string]any{"name": name, "description": "Check change", "input": map[string]string{"hint": "<diff>"}}}})
			synctest.Wait()
			got, err := runtimeCall(t, f.r, proto.MethodSessionCatalog, id, nil)
			inv := got.(proto.RuntimeCatalog)
			if err != nil || len(inv.Commands) != 1 || inv.Commands[0].Name != name || inv.Commands[0].ArgumentHint != "<diff>" {
				t.Fatalf("inventory %+v: %v", got, err)
			}
		}
		send := f.call(t, "session.send", id, map[string]any{"text": "check", "client_msg_id": "owner", "selected_skills": []proto.RuntimeSkill{{Name: "design", Path: "/example/design/SKILL.md", Ref: "bound"}}})
		frame := agent.expect(t, acp.MethodSessionPrompt)
		req := decode[acp.PromptRequest](t, frame.Params)
		if len(req.Prompt) != 1 || !strings.Contains(req.Prompt[0].Text, "/example/design/SKILL.md") || !strings.Contains(req.Prompt[0].Text, "check") {
			t.Fatalf("prompt %s", frame.Params)
		}
		f.writeStep(t, 0, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		agent.reply(t, frame.ID, map[string]string{"stopReason": "end_turn"})
	})
}

func TestCommandCatalogImmediatelyAfterOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id := "agy-" + fixtureCascade
		start := f.call(t, "session.start", id, map[string]any{"cwd": f.cwd})
		agent := f.agent(t)
		agent.open(t, acp.MethodSessionNew)
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateCommands, "availableCommands": []any{map[string]string{"name": "compact"}}})
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		got, err := runtimeCall(t, f.r, proto.MethodSessionCatalog, id, nil)
		if err != nil {
			t.Fatal(err)
		}
		cmds := got.(proto.RuntimeCatalog).Commands
		if len(cmds) != 1 || cmds[0].Name != "compact" || cmds[0].Execution != proto.SlashExecutionPrompt {
			t.Fatalf("lost startup menu: %+v", cmds)
		}
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateCommands, "availableCommands": []any{}})
		synctest.Wait()
		got, err = runtimeCall(t, f.r, proto.MethodSessionCatalog, id, nil)
		if err != nil || got.(proto.RuntimeCatalog).Commands == nil || len(got.(proto.RuntimeCatalog).Commands) != 0 {
			t.Fatalf("stale menu: %+v %v", got, err)
		}
		if _, err := runtimeCall(t, f.r, "session.send", id, map[string]any{"text": "/compact", "client_msg_id": "after-withdrawal"}); err == nil {
			t.Fatal("a withdrawn command was delivered as model input")
		}
	})
}

func TestCommandCatalogNewSessionRequiresOwnIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		var s row
		s.SessionID = "agy-" + fixtureCascade
		s.Cwd = f.cwd
		s.Conversation = fixtureConversation
		done := make(chan error, 1)
		go func() { _, err := f.r.startServer(t.Context(), s, ServerProfile{}); done <- err }()
		agent := f.agent(t)
		init := agent.expect(t, acp.MethodInitialize)
		agent.reply(t, init.ID, map[string]any{"protocolVersion": 1})
		open := agent.expect(t, acp.MethodSessionNew)
		agent.reply(t, open.ID, map[string]any{"models": fixtureModels()})
		if err := <-done; err == nil || !strings.Contains(err.Error(), "invalid conversation ID") {
			t.Fatalf("stale ID accepted: %v", err)
		}
	})
}
