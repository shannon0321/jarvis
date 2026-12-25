package claude

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLiveModelRefusalFallbackUpdatesModelRetractsMessagesAndClearsOnRestore(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Check refusal handling", nil)
	_ = take(t, f.ctx, p.received)
	f.call(t, "session.watch", map[string]any{"session_id": sid}, nil)

	// A refused partial response is streamed and emitted before model_refusal_fallback retracts it.
	p.emit(t,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"primary-model","usage":{"input_tokens":100}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial refused output"}}}`,
		`{"type":"assistant","uuid":"refused-msg-1","message":{"id":"m1","model":"primary-model","content":[{"type":"text","text":"partial refused output"}]}}`,
		`{"type":"system","subtype":"model_refusal_fallback","uuid":"refusal-1","trigger":"refusal","direction":"retry","scope":"session","original_model":"primary-model","fallback_model":"fallback-model","api_refusal_category":"synthetic-policy","api_refusal_explanation":"Upstream refused the request","retracted_message_uuids":["refused-msg-1","never-seen-uuid"],"api_refusal_cyber_verification":{"type":"secret-hidden"},"content":"Switched after refusal"}`,
		`{"type":"system","subtype":"model_refusal_fallback","uuid":"refusal-local","trigger":"refusal","direction":"retry","scope":"local","original_model":"primary-model","fallback_model":"local-model","content":"Local helper fallback"}`,
		`{"type":"system","subtype":"model_refusal_no_fallback","uuid":"refusal-none","original_model":"primary-model","api_refusal_category":"synthetic-policy","api_refusal_explanation":"No fallback available","content":"Refused without switch"}`,
		`{"type":"assistant","uuid":"fallback-reply","message":{"id":"m2","model":"fallback-model","content":[{"type":"text","text":"Fallback answer"}]}}`,
		`{"type":"result","subtype":"success","result":"Fallback answer"}`,
	)

	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"model":"fallback-model"`, `"model_fallback":{"subtype":"model_refusal_fallback"`))

	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)

	var refusals []*proto.ModelRefusal
	for _, it := range pg.Items {
		if it.Text == "partial refused output" {
			t.Fatalf("retracted partial message remained in items: %+v", pg.Items)
		}
		if it.Facets != nil && it.Facets.Notice != nil && it.Facets.Notice.Code == proto.NoticeCodeUnknownEvent {
			t.Fatalf("refusal frame produced unknown_event notice: %+v", it)
		}
		if it.ModelRefusal != nil {
			if it.Facets == nil || it.Facets.Notice == nil || it.Facets.Notice.Code != proto.NoticeCodeModelFallback {
				t.Fatalf("refusal item missing model_fallback notice code: %+v", it)
			}
			raw, _ := json.Marshal(it)
			if strings.Contains(string(raw), "secret-hidden") || strings.Contains(string(raw), "cyber_verification") {
				t.Fatalf("unreviewed refusal field leaked to wire: %s", raw)
			}
			refusals = append(refusals, it.ModelRefusal)
		}
	}
	if len(refusals) != 3 {
		t.Fatalf("got %d refusal notices, want 3: %+v", len(refusals), refusals)
	}
	if refusals[0].Subtype != "model_refusal_fallback" || refusals[0].OriginalModel != "primary-model" ||
		refusals[0].FallbackModel != "fallback-model" || refusals[0].Category != "synthetic-policy" ||
		refusals[0].Scope != "session" || refusals[0].Explanation != "Upstream refused the request" ||
		refusals[0].Text != "Switched after refusal" {
		t.Fatalf("session refusal mismatch: %+v", refusals[0])
	}
	if refusals[1].Scope != "local" || refusals[1].FallbackModel != "local-model" {
		t.Fatalf("local refusal mismatch: %+v", refusals[1])
	}
	if refusals[2].Subtype != "model_refusal_no_fallback" || refusals[2].FallbackModel != "" ||
		refusals[2].Text != "Refused without switch" {
		t.Fatalf("no-fallback refusal mismatch: %+v", refusals[2])
	}

	// Next turn answered by the original model clears the session's active ModelFallback.
	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "Try primary again"}, nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t,
		`{"type":"assistant","uuid":"primary-reply","message":{"id":"m3","model":"primary-model","content":[{"type":"text","text":"Back on primary"}]}}`,
		`{"type":"result","subtype":"success","result":"Back on primary"}`,
	)
	f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		return has(`"status":"idle"`, `"Back on primary"`)(raw) && !strings.Contains(string(raw), `"model_fallback"`)
	})

	select {
	case e := <-f.unhandled:
		t.Fatalf("unexpected unhandled event: %+v", e)
	default:
	}
}

func TestLiveModelFallbackConsentNotificationAndInformational(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Check system notices", nil)
	_ = take(t, f.ctx, p.received)

	p.emit(t,
		`{"type":"system","subtype":"status","status":"compacting"}`,
		`{"type":"system","subtype":"notification","uuid":"n1","key":"error-compacting-conversation","text":"Error compacting conversation","priority":"immediate","color":"error"}`,
		`{"type":"system","subtype":"notification","uuid":"n2","key":"empty-note","text":"   ","priority":"low"}`,
		`{"type":"system","subtype":"informational","uuid":"i1","content":"Plugin hook warning","level":"warning"}`,
		`{"type":"system","subtype":"informational","uuid":"i2","content":"","level":"info"}`,
		`{"type":"system","subtype":"model_fallback","uuid":"mf1","trigger":"overloaded","original_model":"primary-model","fallback_model":"fallback-model","content":"Switched to fallback-model because primary-model is overloaded"}`,
		`{"type":"system","subtype":"model_fallback","uuid":"mf2","trigger":"server_error","original_model":"primary-model","fallback_model":"backup-model","content":""}`,
		`{"type":"system","subtype":"model_consent_fallback","uuid":"mc1","choice":"cancelled","original_model":"primary-model","fallback_model":"consent-model","persisted_as_default":false,"content":"Switched to consent-model for this session"}`,
		`{"type":"result","subtype":"success","result":"Done"}`,
	)

	f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		return has(`"status":"idle"`, `"model":"consent-model"`)(raw) &&
			!strings.Contains(string(raw), `"compaction"`) &&
			!strings.Contains(string(raw), `"model_fallback"`)
	})

	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)

	wantTexts := []string{
		"Error compacting conversation",
		"Plugin hook warning",
		"Switched to fallback-model because primary-model is overloaded",
		"primary-model → backup-model (server_error)",
		"Switched to consent-model for this session",
	}
	var gotTexts []string
	var fallbackCount int
	for _, it := range pg.Items {
		if it.Kind != proto.KindNotice {
			continue
		}
		if it.Facets != nil && it.Facets.Notice != nil {
			if it.Facets.Notice.Code == proto.NoticeCodeUnknownEvent {
				t.Fatalf("handled system event surfaced as unknown_event: %+v", it)
			}
			if it.Facets.Notice.Code == proto.NoticeCodeModelFallback {
				fallbackCount++
			}
		}
		if it.Text != "" {
			gotTexts = append(gotTexts, it.Text)
		}
	}
	if !slices.Equal(gotTexts, wantTexts) || fallbackCount != 3 {
		t.Fatalf("notice texts = %q (fallbackCount=%d), want %q (3)", gotTexts, fallbackCount, wantTexts)
	}
	select {
	case e := <-f.unhandled:
		t.Fatalf("unexpected unhandled event: %+v", e)
	default:
	}
}

func TestLiveConversationResetUpdatesSessionIDAcrossRestart(t *testing.T) {
	t.Parallel()
	const resetID = "c1234567-1234-4234-8234-123456789abc"
	state := filepath.Join(t.TempDir(), "companions", "claude.json")
	f := connect(t, withState(state))
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "/clear", nil)
	_ = take(t, f.ctx, p.received)

	p.emit(t,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"primary-model","usage":{"input_tokens":500}}}}`,
		`{"type":"conversation_reset","uuid":"`+resetID+`","new_conversation_id":"`+resetID+`","session_id":"`+sid+`","trigger":"clear"}`,
		`{"type":"result","subtype":"success","result":""}`,
	)
	f.next(t, "runtime.sessions", has(`"status":"idle"`))

	select {
	case e := <-f.unhandled:
		t.Fatalf("conversation_reset surfaced as unhandled: %+v", e)
	default:
	}
	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)
	for _, it := range pg.Items {
		if it.Facets != nil && it.Facets.Notice != nil && it.Facets.Notice.Code == proto.NoticeCodeUnknownEvent {
			t.Fatalf("conversation_reset emitted unknown_event: %+v", it)
		}
	}

	// State persisted the new native session ID before reconnect.
	storedList := readStored(t, state)
	if len(storedList) != 1 || storedList[0].Session != sid || storedList[0].Native != resetID {
		t.Fatalf("stored state after conversation_reset = %+v, want native=%s", storedList, resetID)
	}

	// Reconnecting in a new runtime resumes the reset conversation ID, never the old session ID.
	g := connect(t, withState(state))
	_ = take(t, g.ctx, g.hello)
	g.next(t, "runtime.sessions", has(`"session_id":"`+sid+`"`, `"transcript":"`+resetID+`"`))
	g.call(t, "session.resume", map[string]any{"resume_session_id": sid, "text": "Fresh prompt"}, nil)
	child := take(t, g.ctx, g.process)
	argv := strings.Join(child.spec.Args, " ")
	if !strings.Contains(argv, "--resume "+resetID) || strings.Contains(argv, "--resume "+sid) {
		t.Fatalf("reconnect argv %q did not resume reset conversation %s", argv, resetID)
	}

	// If the worker exits right after a subsequent conversation_reset before any result,
	// reopening starts a fresh session under the new conversation ID instead of resuming the old one.
	const resetID2 = "d1234567-1234-4234-8234-123456789abc"
	_ = take(t, g.ctx, child.received)
	child.emit(t, `{"type":"conversation_reset","uuid":"`+resetID2+`","new_conversation_id":"`+resetID2+`","trigger":"clear"}`)
	child.Stop()
	g.next(t, "runtime.sessions", has(`"session_id":"`+sid+`"`, `"status":"offline"`))
	g.call(t, "session.send", map[string]any{"session_id": sid, "text": "After immediate exit"}, nil)
	reopened := take(t, g.ctx, g.process)
	reopenArgv := strings.Join(reopened.spec.Args, " ")
	if !strings.Contains(reopenArgv, "--session-id "+resetID2) || strings.Contains(reopenArgv, "--resume ") {
		t.Fatalf("reopen argv %q after pre-result reset did not use --session-id %s", reopenArgv, resetID2)
	}

	// A rotated session_id announced by system/init is persisted as NativeID as well.
	const initRotated = "e1234567-1234-4234-8234-123456789abc"
	_ = take(t, g.ctx, reopened.received)
	reopened.emit(t,
		`{"type":"system","subtype":"init","uuid":"init-rot","session_id":"`+initRotated+`","model":"sonnet","claude_code_version":"2.1.330"}`,
		`{"type":"result","subtype":"success","result":"ok"}`,
	)
	g.next(t, "runtime.sessions", has(`"status":"idle"`, `"ok"`))
	storedList = readStored(t, state)
	if len(storedList) != 1 || storedList[0].Native != initRotated {
		t.Fatalf("stored state after init rotation = %+v, want native=%s", storedList, initRotated)
	}
}

func TestLiveKeepAliveIsSilentAndUnknownEventCarriesTypeArg(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)

	// Catalog probe (d.s == nil) also ignores keep_alive frames silently.
	modelsDone := make(chan error, 1)
	go func() {
		var out proto.LauncherModels
		modelsDone <- f.peer.Call(f.ctx, "launchers.models", map[string]any{"launcher": "wrapped", "cwd": t.TempDir(), "refresh": true}, &out)
	}()
	probe := take(t, f.ctx, f.process)
	initReq := take(t, f.ctx, probe.received)
	var req struct {
		ID string `json:"request_id"`
	}
	if err := json.Unmarshal(initReq, &req); err != nil {
		t.Fatal(err)
	}
	probe.emit(t,
		`{"type":"keep_alive","startup_mark":"prewarm"}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"`+req.ID+`","response":{"models":[{"value":"sonnet","displayName":"Sonnet"}]}}}`,
	)
	if err := take(t, f.ctx, modelsDone); err != nil {
		t.Fatalf("launchers.models: %v", err)
	}

	p := f.start(t, "Ping", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t,
		`{"type":"keep_alive"}`,
		`{"type":"keep_alive","startup_mark":"ready"}`,
		`{"type":"brand_new_unhandled"}`,
		`{"type":"result","subtype":"success","result":"Pong"}`,
	)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"Pong"`))

	e := take(t, f.ctx, f.unhandled)
	if e.EventKind != "brand_new_unhandled" {
		t.Fatalf("unhandled event = %+v, want brand_new_unhandled", e)
	}
	select {
	case extra := <-f.unhandled:
		t.Fatalf("keep_alive triggered unhandled callback: %+v", extra)
	default:
	}

	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)
	unknownCount := 0
	for _, it := range pg.Items {
		if it.Facets != nil && it.Facets.Notice != nil && it.Facets.Notice.Code == proto.NoticeCodeUnknownEvent {
			unknownCount++
			if got := it.Facets.Notice.Args["type"]; got != "brand_new_unhandled" {
				t.Fatalf("unknown_event notice missing args[type]: %+v", it.Facets.Notice.Args)
			}
		}
	}
	if unknownCount != 1 {
		t.Fatalf("unknown_event notice count = %d, want 1", unknownCount)
	}
}
