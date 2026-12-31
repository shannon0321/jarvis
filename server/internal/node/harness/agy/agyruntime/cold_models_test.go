package agyruntime

import (
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// openUnlisted answers as agy does when its upstream fails while it starts: the reply leaves "models" out.
func (a *fakeAgent) openUnlisted(t *testing.T, method string) agentFrame {
	t.Helper()
	init := a.expect(t, acp.MethodInitialize)
	a.reply(t, init.ID, map[string]any{"protocolVersion": 1})
	f := a.expect(t, method)
	a.reply(t, f.ID, map[string]any{"sessionId": fixtureConversation,
		"modes": map[string]any{"currentModeId": "default", "availableModes": []map[string]string{{"id": "default"}, {"id": "plan"}}}})
	return f
}

// refusedAsUnread fails unless err says that no model list was read, nothing was delivered and it may be tried again.
func refusedAsUnread(t *testing.T, err error) {
	t.Helper()
	var refused *rpc.Error
	var data struct {
		Delivered string `json:"delivered"`
		Retryable bool   `json:"retryable"`
	}
	if !errors.As(err, &refused) || refused.Code != "model_catalog_unavailable" ||
		json.Unmarshal(refused.Data, &data) != nil || data.Delivered != "none" || !data.Retryable {
		t.Fatalf("error = %#v, want a retryable model_catalog_unavailable with nothing delivered", err)
	}
}

// The scheduled run of 12-25 17:15: the first server since the node started could not read its models. Another reads
// them, resumes the conversation the first one opened and takes the model that was asked for.
func TestAServerThatListedNoModelIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id := "agy-" + fixtureCascade
		start := f.call(t, "session.start", id, map[string]any{"cwd": f.cwd, "model": "example-neon-xhigh"})
		cold := f.agent(t)
		f.stored(t)
		cold.openUnlisted(t, acp.MethodSessionNew)
		next := f.agent(t)
		resumed := next.open(t, acp.MethodSessionResume)
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := decode[acp.SessionRequest](t, resumed.Params).SessionID; got != fixtureConversation || !stopped(cold) {
			t.Fatalf("resumed %q, cold server stopped %t", got, stopped(cold))
		}
		send := f.call(t, "session.send", id, map[string]any{"text": "run"})
		set := next.expect(t, acp.MethodSessionSetModel)
		if got := decode[acp.SetModelRequest](t, set.Params).ModelID; got != "example-neon-xhigh" {
			t.Fatalf("set model = %q", got)
		}
		next.reply(t, set.ID, map[string]any{})
		next.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 0, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}

func TestAStartIsNotRefusedForGoodWhileNoServerListsModels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		begun := time.Now()
		start := f.call(t, "session.start", "agy-"+fixtureCascade, map[string]any{"cwd": f.cwd, "model": "example-neon-xhigh"})
		var servers []*fakeAgent
		for _, method := range []string{acp.MethodSessionNew, acp.MethodSessionResume, acp.MethodSessionResume} {
			agent := f.agent(t)
			f.stored(t)
			agent.openUnlisted(t, method)
			servers = append(servers, agent)
		}
		refusedAsUnread(t, start.wait(t))
		if waited := time.Since(begun); waited != 5*time.Second {
			t.Fatalf("waited %s between servers, want 1s then 4s", waited)
		}
		synctest.Wait()
		for i, agent := range servers {
			if !stopped(agent) {
				t.Fatalf("server %d still runs", i)
			}
		}
		if len(f.agents) != 0 {
			t.Fatal("a fourth server was started")
		}
		f.close()
	})
}

// A server that was slow to say it has no models is not replaced: the caller of the send waits no longer.
func TestASlowServerIsNotReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		start := f.call(t, "session.start", "agy-"+fixtureCascade, map[string]any{"cwd": f.cwd, "model": "example-neon-xhigh"})
		slow := f.agent(t)
		time.Sleep(modelPatience)
		slow.openUnlisted(t, acp.MethodSessionNew)
		refusedAsUnread(t, start.wait(t))
		synctest.Wait()
		if len(f.agents) != 0 {
			t.Fatal("the slow server was replaced")
		}
		f.close()
	})
}

// A conversation resumed during an outage, with its launcher's models known from before: the refusal of set_model is
// no verdict on the model, and the next send starts a server that can read the list.
func TestARefusalFromAServerWithoutModelsIsRetriedOnAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, first := f.started(t, nil)
		f.stored(t)
		if err := first.Stop(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		send := f.call(t, "session.send", id, map[string]any{"text": "run", "model": "example-neon-xhigh"})
		var last *fakeAgent
		for range 3 {
			last = f.agent(t)
			last.openUnlisted(t, acp.MethodSessionResume)
		}
		set := last.expect(t, acp.MethodSessionSetModel)
		last.fail(t, set.ID, acp.CodeInvalidParams, "Unknown model ID: example-neon-xhigh")
		refusedAsUnread(t, send.wait(t))
		synctest.Wait()
		if !stopped(last) {
			t.Fatal("the server that cannot read its models was kept")
		}
		again := f.call(t, "session.send", id, map[string]any{"text": "run", "model": "example-neon-xhigh"})
		healthy := f.agent(t)
		healthy.open(t, acp.MethodSessionResume)
		set = healthy.expect(t, acp.MethodSessionSetModel)
		healthy.reply(t, set.ID, map[string]any{})
		healthy.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 0, "USER_INPUT")
		if err := again.wait(t); err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}

// A server that listed its models and refuses one says something of the model: the refusal stands.
func TestARefusalFromAServerWithModelsStands(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		send := f.call(t, "session.send", id, map[string]any{"text": "run", "model": "example-neon-xhigh"})
		set := agent.expect(t, acp.MethodSessionSetModel)
		agent.fail(t, set.ID, acp.CodeInvalidParams, "Unknown model ID: example-neon-xhigh")
		var refused *rpc.Error
		if err := send.wait(t); !errors.As(err, &refused) || refused.Code != "invalid_argument" {
			t.Fatalf("error = %#v, want invalid_argument", err)
		}
		synctest.Wait()
		if stopped(agent) || len(f.agents) != 0 {
			t.Fatal("the server was replaced")
		}
		f.close()
	})
}

const staleKeyWarning = "\n⚠ agent executor error: failed to construct executor: unknown model key MODEL_PLACEHOLDER_M123: model not found\n"

func TestStaleModelKeyResumesTheSameConversationOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"model": "example-neon-xhigh", "is_main": true, "assistant": true})
		f.stored(t)
		send := f.call(t, "session.send", id, map[string]any{"text": "hello", "client_msg_id": "input-1"})
		selectModel := func(a *fakeAgent) {
			set := a.expect(t, acp.MethodSessionSetModel)
			if got := decode[acp.SetModelRequest](t, set.Params).ModelID; got != "example-neon-xhigh" {
				t.Fatalf("model=%s", got)
			}
			a.reply(t, set.ID, map[string]any{})
		}
		selectModel(agent)
		first := agent.expect(t, acp.MethodSessionPrompt)
		agent.chunk(t, acp.UpdateAgentChunk, staleKeyWarning)
		agent.reply(t, first.ID, map[string]any{"stopReason": "end_turn"})
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(f.agents) != 1 {
			s := f.session(id)
			t.Fatalf("fresh servers=%d, kind=%q error=%q", len(f.agents), s.TurnErrorKind, s.TurnError)
		}
		fresh := f.agent(t)
		resume := fresh.open(t, acp.MethodSessionResume)
		if !stopped(agent) || decode[acp.SessionRequest](t, resume.Params).SessionID != fixtureConversation {
			t.Fatal("failed to resume the original conversation")
		}
		selectModel(fresh)
		next := fresh.expect(t, acp.MethodSessionPrompt)
		// The native store has the user step and an error. Neither appears in the JSONL export.
		blocks := decode[acp.PromptRequest](t, next.Params).Prompt
		if len(blocks) != 1 || blocks[0].Text != prompts.RenderModelRetry() {
			t.Fatalf("expected only a continuation, got %s", next.Params)
		}
		f.writeStep(t, 2, "USER_INPUT")
		fresh.chunk(t, acp.UpdateAgentChunk, "Done.")
		fresh.reply(t, next.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		started := f.host.of(proto.EventTurnStarted)
		if len(started) != 1 || decode[proto.TurnBoundary](t, started[0]).ClientMessageID != "" || len(f.host.of(proto.EventTurnEnded)) != 1 {
			t.Fatalf("turn boundaries=%s", started)
		}
		if s := f.session(id); s.Status != proto.StatusIdle || s.TurnError != "" || s.Model != "example-neon-xhigh" || s.Effort != "xhigh" {
			t.Fatalf("status=%s, error=%q, model=%s/%s", s.Status, s.TurnError, s.Model, s.Effort)
		}
		f.close()
	})
}

func TestStaleModelKeyStopsAfterOneContinuation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"is_main": true, "assistant": true})
		f.stored(t)
		send := f.call(t, "session.send", id, map[string]any{"text": "hello", "client_msg_id": "input-1"})
		for attempt := 0; attempt < 2; attempt++ {
			if attempt > 0 {
				agent = f.agent(t)
				agent.open(t, acp.MethodSessionResume)
			}
			prompt := agent.expect(t, acp.MethodSessionPrompt)
			agent.chunk(t, acp.UpdateAgentChunk, staleKeyWarning)
			agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		}
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s := f.session(id)
		if len(f.agents) != 0 || s.Status != proto.StatusIdle || s.TurnErrorKind != proto.TurnErrorTransient || s.TurnError == "" {
			t.Fatalf("servers=%d, status=%s, kind=%s, error=%q", len(f.agents), s.Status, s.TurnErrorKind, s.TurnError)
		}
		f.close()
	})
}

func TestStaleModelKeyDoesNotContinueAfterToolWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"is_main": true, "assistant": true})
		f.stored(t)
		prompt := f.prompted(t, agent, id, "hello", "input-1", 0)
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "call-1", "title": "Read file", "kind": "read", "status": "completed"})
		agent.chunk(t, acp.UpdateAgentChunk, staleKeyWarning)
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		s := f.session(id)
		if len(f.agents) != 0 || len(agent.frames) != 0 || s.Status != proto.StatusIdle || s.TurnErrorKind != proto.TurnErrorTransient || s.TurnErrorCode != "model_catalog_unavailable" {
			t.Fatalf("servers=%d status=%s kind=%s code=%s", len(f.agents), s.Status, s.TurnErrorKind, s.TurnErrorCode)
		}
		f.close()
	})
}

func TestStaleModelKeyCannotDowngradeOnAPartialCatalog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"model": "example-neon-xhigh", "is_main": true, "assistant": true})
		f.stored(t)
		send := f.call(t, "session.send", id, map[string]any{"text": "hello", "client_msg_id": "input-1"})
		set := agent.expect(t, acp.MethodSessionSetModel)
		agent.reply(t, set.ID, map[string]any{})
		prompt := agent.expect(t, acp.MethodSessionPrompt)
		agent.chunk(t, acp.UpdateAgentChunk, staleKeyWarning)
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		fresh := f.agent(t)
		init := fresh.expect(t, acp.MethodInitialize)
		fresh.reply(t, init.ID, map[string]any{"protocolVersion": 1})
		resume := fresh.expect(t, acp.MethodSessionResume)
		models := fixtureModels()
		models["availableModels"] = models["availableModels"].([]map[string]string)[:1]
		fresh.reply(t, resume.ID, map[string]any{"sessionId": fixtureConversation, "models": models})
		synctest.Wait()
		s := f.session(id)
		if len(fresh.frames) != 0 || s.Model != "example-neon-xhigh" || s.TurnErrorKind != proto.TurnErrorTransient {
			t.Fatalf("frames=%d model=%s kind=%s", len(fresh.frames), s.Model, s.TurnErrorKind)
		}
		again := f.call(t, "session.send", id, map[string]any{"text": "next", "model": "example-neon-xhigh"})
		next := f.agent(t)
		next.reply(t, next.expect(t, acp.MethodInitialize).ID, map[string]any{"protocolVersion": 1})
		next.reply(t, next.expect(t, acp.MethodSessionResume).ID, map[string]any{"sessionId": fixtureConversation, "models": models})
		refusedAsUnread(t, again.wait(t))
		if len(next.frames) != 0 {
			t.Fatal("second send changed effort")
		}
		f.close()
	})
}

func TestStaleModelKeySkipsChangedSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, a := f.started(t, map[string]any{"is_main": true, "assistant": true})
		f.stored(t)
		prompt := f.prompted(t, a, id, "hello", "input-1", 0)
		if _, err := runtimeCall(t, f.r, "session.modes", id, map[string]any{"model": "example-neon-xhigh"}); err != nil {
			t.Fatal(err)
		}
		a.chunk(t, acp.UpdateAgentChunk, staleKeyWarning)
		a.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		if len(f.agents) != 0 || stopped(a) || f.session(id).Model != "example-neon-xhigh" {
			t.Fatal("recovered across a selection change")
		}
		f.close()
	})
}

func TestStaleModelKeyKeepsErrorWhenContinuationIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, a := f.started(t, map[string]any{"is_main": true, "assistant": true})
		f.stored(t)
		prompt := f.prompted(t, a, id, "hello", "input-1", 0)
		a.chunk(t, acp.UpdateAgentChunk, staleKeyWarning)
		a.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		next := f.agent(t)
		next.open(t, acp.MethodSessionResume)
		next.fail(t, next.expect(t, acp.MethodSessionPrompt).ID, acp.CodeInternal, "refused")
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusIdle || s.TurnErrorKind != proto.TurnErrorTransient || s.TurnError == "" {
			t.Fatalf("status=%s kind=%s error=%q", s.Status, s.TurnErrorKind, s.TurnError)
		}
		f.close()
	})
}

func TestStaleModelKeyCannotContinueOnAnUnknownDefault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id := "agy-" + fixtureCascade
		start := f.call(t, "session.start", id, map[string]any{"cwd": f.cwd, "is_main": true, "assistant": true})
		a := f.agent(t)
		a.openUnlisted(t, acp.MethodSessionNew)
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		f.stored(t)
		prompt := f.prompted(t, a, id, "hello", "input-1", 0)
		a.chunk(t, acp.UpdateAgentChunk, staleKeyWarning)
		a.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		if len(f.agents) != 0 || stopped(a) || f.session(id).TurnErrorKind != proto.TurnErrorTransient {
			t.Fatal("a default without a native ID cannot be resumed on a different server")
		}
	})
}
