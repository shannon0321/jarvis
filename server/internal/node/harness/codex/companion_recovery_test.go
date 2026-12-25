package codex

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assetrecovery"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type recoveryFixtureOpts struct {
	policy        *launchpolicy.RestrictedAssetRecovery
	resolvePolicy func(string) (launchpolicy.RestrictedAssetRecovery, bool, error)
	statePath     string
	onEvent       func(assetrecovery.Event)
	onUnhandled   func(UnhandledEvent)
	logf          func(string, ...any)
}

func companionWithRecovery(t *testing.T, ctx context.Context, opts recoveryFixtureOpts) (*rpc.Peer, *appFixture, <-chan runtimeFixtureEvent) {
	t.Helper()
	native, app := newAppFixture(t)
	events := make(chan runtimeFixtureEvent, 128)
	profile := Profile{
		Name:                    "codex-relay",
		Command:                 "codex",
		RestrictedAssetRecovery: opts.policy,
	}
	r := NewRuntime(Config{
		Dialect:                        "codex",
		Clock:                          clockFixture{},
		PersonaExecutable:              filepath.Join(string(filepath.Separator), "fixture", "personad"),
		Profiles:                       []Profile{profile},
		TicketIssuer:                   ticketFixture{},
		State:                          opts.statePath,
		ResolveRestrictedAssetRecovery: opts.resolvePolicy,
		OnRestrictedAssetRecovery:      opts.onEvent,
		OnUnhandledEvent:               opts.onUnhandled,
		Logf:                           opts.logf,
		Spawner:                        spawnFixture(func(context.Context, Launch) (io.ReadWriteCloser, error) { return native, nil }),
	})
	runtimeSide, nodeSide := net.Pipe()
	t.Cleanup(func() { _ = runtimeSide.Close(); _ = nodeSide.Close() })
	node := rpc.New("node", nodeSide)
	node.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		select {
		case events <- runtimeFixtureEvent{method: method, raw: append(json.RawMessage(nil), raw...)}:
		default:
		}
		return map[string]bool{"ok": true}, nil
	}
	go func() { _ = node.Serve(ctx, nodeSide) }()
	go func() { _ = r.Serve(ctx, runtimeSide) }()
	return node, app, events
}

func waitForSessionRow(t *testing.T, ctx context.Context, node *rpc.Peer, id string, match func(proto.Session) bool) proto.Session {
	t.Helper()
	for {
		var row proto.Session
		if err := node.Call(ctx, "session.info", map[string]string{"session_id": id}, &row); err == nil && match(row) {
			return row
		}
		select {
		case <-ctx.Done():
			var row proto.Session
			_ = node.Call(context.Background(), "session.info", map[string]string{"session_id": id}, &row)
			t.Fatalf("timed out waiting for session state (last row: status=%q model=%q effort=%q thread=%q turn_error=%q): %v",
				row.Status, row.Model, row.Effort, row.SourceThreadID, row.TurnError, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestRestrictedAssetRecoveryRollsBackPollutedTurnAndKeepsModel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var recEvents []assetrecovery.Event
	var evMu sync.Mutex
	var logs []string
	var logMu sync.Mutex
	unhandled := make(chan UnhandledEvent, 8)

	node, app, _ := companionWithRecovery(t, ctx, recoveryFixtureOpts{
		policy: &launchpolicy.RestrictedAssetRecovery{
			Enabled:        true,
			ErrorPatterns:  []string{`409\s+Conflict`, `policy_conflict_409`},
			EntityPatterns: []string{`entity=([^\s,;]+)`},
			MaxRetries:     1,
		},
		onEvent: func(ev assetrecovery.Event) {
			evMu.Lock()
			recEvents = append(recEvents, ev)
			evMu.Unlock()
		},
		onUnhandled: func(e UnhandledEvent) { unhandled <- e },
		logf: func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, format)
			logMu.Unlock()
		},
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.answer(app.receive("initialize"), map[string]any{})
		app.receive("initialized")
		app.answer(app.receive("thread/start"), map[string]any{
			"thread":          map[string]string{"id": "thread-main"},
			"model":           "model-primary",
			"reasoningEffort": "high",
		})

		// Turn 1 completes cleanly and must survive the later rollback of Turn 2.
		t1 := app.receive("turn/start")
		app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-clean-1"}})
		app.answer(t1, map[string]any{"turn": map[string]string{"id": "turn-clean-1"}, "model": "model-primary", "reasoningEffort": "high"})
		app.onThread("item/completed", map[string]any{"turnId": "turn-clean-1", "item": map[string]any{
			"type": "userMessage", "id": "u-1", "content": []map[string]string{{"type": "text", "text": "Inspect clean docs first"}},
		}})
		app.onThread("item/completed", map[string]any{"turnId": "turn-clean-1", "item": map[string]string{
			"type": "agentMessage", "id": "a-1", "text": "Clean baseline completed.",
		}})
		app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "turn-clean-1", "status": "completed"}})

		// Turn 2 hits a restricted-asset 409 conflict after emitting polluted tool output.
		t2 := app.receive("turn/start")
		app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-polluted-2"}})
		app.answer(t2, map[string]any{"turn": map[string]string{"id": "turn-polluted-2"}, "model": "model-primary", "reasoningEffort": "high"})
		app.onThread("item/completed", map[string]any{"turnId": "turn-polluted-2", "item": map[string]any{
			"type": "userMessage", "id": "u-2", "content": []map[string]string{{"type": "text", "text": "Now summarize the linked references"}},
		}})
		app.onThread("item/completed", map[string]any{"turnId": "turn-polluted-2", "item": map[string]string{
			"type": "agentMessage", "id": "a-polluted", "text": "Polluted output that must be rolled back",
		}})
		app.onThread("error", map[string]any{
			"turnId":    "turn-polluted-2",
			"willRetry": false,
			"error":     map[string]any{"message": "HTTP 409 Conflict: policy_conflict_409 entity=https://docs.example.test/doc/restricted-1"},
		})
		app.onThread("turn/completed", map[string]any{
			"turn": map[string]any{
				"id":     "turn-polluted-2",
				"status": "failed",
				"error":  map[string]any{"message": "HTTP 409 Conflict: policy_conflict_409 entity=https://docs.example.test/doc/restricted-1"},
			},
		})
		// A trailing idle status notification from the failed turn must not drop Working during recovery.
		app.onThread("thread/status/changed", map[string]any{"status": "idle"})

		// Expect thread/rollback for 1 turn, keeping turn-clean-1 intact.
		rb := app.receive("thread/rollback")
		var rbParams struct {
			ThreadID string `json:"threadId"`
			NumTurns int    `json:"numTurns"`
		}
		if err := json.Unmarshal(rb.Params, &rbParams); err != nil || rbParams.ThreadID != "thread-main" || rbParams.NumTurns != 1 {
			t.Errorf("unexpected rollback params: %s (%v)", rb.Params, err)
		}
		app.answer(rb, map[string]any{
			"thread": map[string]any{
				"id": "thread-main",
				"turns": []map[string]any{
					{
						"id":     "turn-clean-1",
						"status": "completed",
						"items": []map[string]any{
							{"type": "userMessage", "id": "u-1", "content": []map[string]string{{"type": "text", "text": "Inspect clean docs first"}}},
							{"type": "agentMessage", "id": "a-1", "text": "Clean baseline completed."},
						},
					},
				},
			},
		})

		// Expect clean retry turn/start on the exact same thread, model, and effort.
		retry := app.receive("turn/start")
		var retryParams struct {
			ThreadID string `json:"threadId"`
			Model    string `json:"model"`
			Effort   string `json:"effort"`
			Input    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(retry.Params, &retryParams); err != nil {
			t.Errorf("unmarshal retry params: %v", err)
		}
		if retryParams.ThreadID != "thread-main" || retryParams.Model != "model-primary" || retryParams.Effort != "high" {
			t.Errorf("retry changed thread/model/effort: %+v", retryParams)
		}
		if len(retryParams.Input) == 0 ||
			!strings.Contains(retryParams.Input[0].Text, "redacted resource (type=doc, tail=...ed-1)") ||
			!strings.Contains(retryParams.Input[0].Text, "Now summarize the linked references") ||
			!strings.Contains(retryParams.Input[0].Text, "Completely skip any resource matching these redacted types or trailing suffixes") {
			t.Errorf("unexpected retry prompt: %+v", retryParams.Input)
		}
		for _, forbidden := range []string{"https://docs.example.test", "docs.example.test", "restricted-1"} {
			if len(retryParams.Input) > 0 && strings.Contains(retryParams.Input[0].Text, forbidden) {
				t.Errorf("retry prompt leaked forbidden token %q:\n%s", forbidden, retryParams.Input[0].Text)
			}
		}
		app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-retry-3"}})
		app.answer(retry, map[string]any{"turn": map[string]string{"id": "turn-retry-3"}, "model": "model-primary", "reasoningEffort": "high"})
		app.onThread("item/completed", map[string]any{"turnId": "turn-retry-3", "item": map[string]string{
			"type": "agentMessage", "id": "a-3", "text": "Completed permitted references; skipped restricted-1.",
		}})
		app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "turn-retry-3", "status": "completed"}})
	}()

	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{
		"launcher": "codex-relay",
		"model":    "model-primary",
		"effort":   "high",
	}, &started)
	id := started.Session.SessionID

	callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Inspect clean docs first", "client_msg_id": "m-1"}, nil)
	waitForSessionRow(t, ctx, node, id, func(row proto.Session) bool {
		return row.Status == proto.StatusIdle && strings.Contains(row.LastText, "Clean baseline completed.")
	})

	callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Now summarize the linked references", "client_msg_id": "m-2"}, nil)
	final := waitForSessionRow(t, ctx, node, id, func(row proto.Session) bool {
		return row.Status == proto.StatusIdle && strings.Contains(row.LastText, "skipped restricted-1")
	})
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if final.Model != "model-primary" || final.Effort != "high" || final.TurnError != "" {
		t.Fatalf("final row mismatch: model=%q effort=%q turn_error=%q", final.Model, final.Effort, final.TurnError)
	}

	var history struct{ Items []proto.Item }
	callFixture(t, ctx, node, "session.items", map[string]string{"session_id": id}, &history)
	var sawClean, sawPolluted, sawNotice, sawFinal bool
	for _, it := range history.Items {
		if strings.Contains(it.Text, "Clean baseline completed.") {
			sawClean = true
		}
		if strings.Contains(it.Text, "Polluted output that must be rolled back") {
			sawPolluted = true
		}
		if strings.Contains(it.Text, "skipped restricted-1") {
			sawFinal = true
		}
		if it.Facets != nil && it.Facets.Notice != nil && it.Facets.Notice.Args["reason"] == "restricted_asset_recovery" {
			sawNotice = it.Facets.Notice.Args["strategy"] == assetrecovery.StrategyRollback
		}
	}
	if !sawClean || sawPolluted || !sawNotice || !sawFinal {
		t.Fatalf("history check failed: clean=%v polluted=%v notice=%v final=%v", sawClean, sawPolluted, sawNotice, sawFinal)
	}

	select {
	case u := <-unhandled:
		t.Fatalf("unexpected unhandled event: %+v", u)
	default:
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(recEvents) != 1 || recEvents[0].Strategy != assetrecovery.StrategyRollback ||
		recEvents[0].Outcome != assetrecovery.OutcomeRetrying || recEvents[0].Model != "model-primary" ||
		recEvents[0].Effort != "high" || recEvents[0].EntityCount != 1 {
		t.Fatalf("unexpected recovery events: %+v", recEvents)
	}
}

func TestRestrictedAssetRecoveryFallsBackToCleanThreadWhenRollbackFails(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	statePath := filepath.Join(t.TempDir(), "codex.json")
	var recEvents []assetrecovery.Event
	var evMu sync.Mutex
	reported := make(chan struct{}, 1)
	unhandled := make(chan UnhandledEvent, 8)

	node, app, _ := companionWithRecovery(t, ctx, recoveryFixtureOpts{
		policy: &launchpolicy.RestrictedAssetRecovery{
			Enabled:        true,
			ErrorPatterns:  []string{`policy_conflict_409`},
			EntityPatterns: []string{`entity=([^\s,;]+)`},
			MaxRetries:     1,
		},
		statePath: statePath,
		onEvent: func(ev assetrecovery.Event) {
			evMu.Lock()
			recEvents = append(recEvents, ev)
			evMu.Unlock()
			select {
			case reported <- struct{}{}:
			default:
			}
		},
		onUnhandled: func(e UnhandledEvent) { unhandled <- e },
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.answer(app.receive("initialize"), map[string]any{})
		app.receive("initialized")
		app.answer(app.receive("thread/start"), map[string]any{
			"thread":          map[string]string{"id": "thread-dirty"},
			"model":           "model-primary",
			"reasoningEffort": "xhigh",
		})

		t1 := app.receive("turn/start")
		app.event("turn/started", map[string]any{"threadId": "thread-dirty", "turn": map[string]string{"id": "turn-1"}})
		app.answer(t1, map[string]any{"turn": map[string]string{"id": "turn-1"}, "model": "model-primary", "reasoningEffort": "xhigh"})
		app.event("item/completed", map[string]any{"threadId": "thread-dirty", "turnId": "turn-1", "item": map[string]string{
			"type": "agentMessage", "id": "a-1", "text": "Initial turn done.",
		}})
		app.event("turn/completed", map[string]any{"threadId": "thread-dirty", "turn": map[string]string{"id": "turn-1", "status": "completed"}})

		t2 := app.receive("turn/start")
		app.event("turn/started", map[string]any{"threadId": "thread-dirty", "turn": map[string]string{"id": "turn-2"}})
		app.answer(t2, map[string]any{"turn": map[string]string{"id": "turn-2"}, "model": "model-primary", "reasoningEffort": "xhigh"})
		app.event("item/completed", map[string]any{"threadId": "thread-dirty", "turnId": "turn-2", "item": map[string]string{
			"type": "agentMessage", "id": "a-dirty", "text": "Dirty content must vanish on clean thread",
		}})
		app.event("turn/completed", map[string]any{
			"threadId": "thread-dirty",
			"turn": map[string]any{
				"id":     "turn-2",
				"status": "failed",
				"error":  map[string]any{"message": "409 Conflict policy_conflict_409 entity=https://docs.example.test/doc/restricted-2"},
			},
		})

		// Rollback is unsupported on this app-server -> must fall back to clean thread/start.
		rb := app.receive("thread/rollback")
		app.write(map[string]any{"id": rb.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})

		cleanStart := app.receive("thread/start")
		var startParams struct {
			Cwd    string         `json:"cwd"`
			Model  string         `json:"model"`
			Config map[string]any `json:"config"`
		}
		if err := json.Unmarshal(cleanStart.Params, &startParams); err != nil {
			t.Errorf("unmarshal clean thread/start: %v", err)
		}
		if startParams.Model != "model-primary" || startParams.Config["model_reasoning_effort"] != "xhigh" {
			t.Errorf("clean thread/start lost model/effort: %+v", startParams)
		}
		// Simulate Codex emitting thread/started before replying to thread/start.
		app.event("thread/started", map[string]any{"thread": map[string]string{"id": "thread-clean-2"}})
		app.answer(cleanStart, map[string]any{
			"thread":          map[string]string{"id": "thread-clean-2"},
			"model":           "model-primary",
			"reasoningEffort": "xhigh",
		})

		retry := app.receive("turn/start")
		var retryParams struct {
			ThreadID string `json:"threadId"`
			Model    string `json:"model"`
			Effort   string `json:"effort"`
			Input    []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(retry.Params, &retryParams); err != nil {
			t.Errorf("unmarshal clean retry turn/start: %v", err)
		}
		if retryParams.ThreadID != "thread-clean-2" || retryParams.Model != "model-primary" || retryParams.Effort != "xhigh" {
			t.Errorf("clean retry target mismatch: %+v", retryParams)
		}
		if len(retryParams.Input) == 0 ||
			!strings.Contains(retryParams.Input[0].Text, "discarded into a clean thread") ||
			!strings.Contains(retryParams.Input[0].Text, "Original audit objective") ||
			!strings.Contains(retryParams.Input[0].Text, "Check additional documents") ||
			!strings.Contains(retryParams.Input[0].Text, "redacted resource (type=doc, tail=...ed-2)") {
			t.Errorf("clean retry prompt missing expected instructions:\n%+v", retryParams.Input)
		}
		for _, forbidden := range []string{"https://docs.example.test", "docs.example.test", "restricted-2"} {
			if len(retryParams.Input) > 0 && strings.Contains(retryParams.Input[0].Text, forbidden) {
				t.Errorf("clean retry prompt leaked forbidden token %q:\n%s", forbidden, retryParams.Input[0].Text)
			}
		}
		app.event("turn/started", map[string]any{"threadId": "thread-clean-2", "turn": map[string]string{"id": "turn-clean-3"}})
		app.answer(retry, map[string]any{"turn": map[string]string{"id": "turn-clean-3"}, "model": "model-primary", "reasoningEffort": "xhigh"})
		app.event("item/completed", map[string]any{"threadId": "thread-clean-2", "turnId": "turn-clean-3", "item": map[string]string{
			"type": "agentMessage", "id": "a-clean-3", "text": "Finished on clean thread; skipped restricted-2.",
		}})
		app.event("turn/completed", map[string]any{"threadId": "thread-clean-2", "turn": map[string]string{"id": "turn-clean-3", "status": "completed"}})
	}()

	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{
		"launcher": "codex-relay",
		"cwd":      "/workspace/demo",
		"model":    "model-primary",
		"effort":   "xhigh",
	}, &started)
	id := started.Session.SessionID

	callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Original audit objective"}, nil)
	waitForSessionRow(t, ctx, node, id, func(row proto.Session) bool {
		return row.Status == proto.StatusIdle && strings.Contains(row.LastText, "Initial turn done.")
	})

	callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Check additional documents"}, nil)
	final := waitForSessionRow(t, ctx, node, id, func(row proto.Session) bool {
		return row.Status == proto.StatusIdle && strings.Contains(row.LastText, "skipped restricted-2")
	})
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if final.SourceThreadID != "thread-clean-2" || final.Model != "model-primary" || final.Effort != "xhigh" || final.TurnError != "" {
		t.Fatalf("final clean-thread row mismatch: %+v", final)
	}

	var history struct{ Items []proto.Item }
	callFixture(t, ctx, node, "session.items", map[string]string{"session_id": id}, &history)
	for _, it := range history.Items {
		if strings.Contains(it.Text, "Dirty content must vanish") {
			t.Fatalf("dirty item survived clean-thread reset: %+v", it)
		}
	}

	rawState, err := os.ReadFile(statePath)
	if err != nil || !strings.Contains(string(rawState), `"thread":"thread-clean-2"`) {
		t.Fatalf("state file did not persist new clean thread: %s (%v)", rawState, err)
	}

	select {
	case u := <-unhandled:
		t.Fatalf("unexpected unhandled event during clean-thread rebuild: %+v", u)
	default:
	}

	// The final turn can become idle before the recovery RPC caller
	// receives its response and publishes the recovery receipt.
	select {
	case <-reported:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	evMu.Lock()
	defer evMu.Unlock()
	if len(recEvents) != 1 || recEvents[0].Strategy != assetrecovery.StrategyCleanThread ||
		recEvents[0].NewThreadID != "thread-clean-2" || recEvents[0].Outcome != assetrecovery.OutcomeRetrying {
		t.Fatalf("unexpected recovery events: %+v", recEvents)
	}
}

func TestRestrictedAssetRecoveryStopsAtMaxRetriesAndSurfacesOriginalError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var recEvents []assetrecovery.Event
	var evMu sync.Mutex

	node, app, _ := companionWithRecovery(t, ctx, recoveryFixtureOpts{
		policy: &launchpolicy.RestrictedAssetRecovery{
			Enabled:        true,
			ErrorPatterns:  []string{`policy_conflict_409`},
			EntityPatterns: []string{`entity=([^\s,;]+)`},
			MaxRetries:     2,
		},
		onEvent: func(ev assetrecovery.Event) {
			evMu.Lock()
			recEvents = append(recEvents, ev)
			evMu.Unlock()
		},
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.answer(app.receive("initialize"), map[string]any{})
		app.receive("initialized")
		app.answer(app.receive("thread/start"), map[string]any{
			"thread": map[string]string{"id": "thread-main"},
			"model":  "model-primary",
		})

		// Initial attempt fails with restricted-1.
		t1 := app.receive("turn/start")
		app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-1"}})
		app.answer(t1, map[string]any{"turn": map[string]string{"id": "turn-1"}, "model": "model-primary"})
		app.onThread("turn/completed", map[string]any{"turn": map[string]any{
			"id": "turn-1", "status": "failed",
			"error": map[string]any{"message": "policy_conflict_409 entity=https://docs.example.test/doc/restricted-1"},
		}})

		// Retry 1 rolls back turn-1 and fails with restricted-2.
		app.answer(app.receive("thread/rollback"), map[string]any{"thread": map[string]any{"id": "thread-main", "turns": []any{}}})
		r1 := app.receive("turn/start")
		app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-2"}})
		app.answer(r1, map[string]any{"turn": map[string]string{"id": "turn-2"}, "model": "model-primary"})
		app.onThread("turn/completed", map[string]any{"turn": map[string]any{
			"id": "turn-2", "status": "failed",
			"error": map[string]any{"message": "policy_conflict_409 entity=https://docs.example.test/doc/restricted-2"},
		}})

		// Retry 2 rolls back turn-2; its prompt must include BOTH redacted summaries without nested wrappers or raw URLs.
		app.answer(app.receive("thread/rollback"), map[string]any{"thread": map[string]any{"id": "thread-main", "turns": []any{}}})
		r2 := app.receive("turn/start")
		if !strings.Contains(string(r2.Params), "redacted resource (type=doc, tail=...ed-1)") ||
			!strings.Contains(string(r2.Params), "redacted resource (type=doc, tail=...ed-2)") {
			t.Errorf("second retry did not carry cumulative redacted skip list: %s", r2.Params)
		}
		for _, forbidden := range []string{"https://docs.example.test", "docs.example.test", "restricted-1", "restricted-2"} {
			if strings.Contains(string(r2.Params), forbidden) {
				t.Errorf("second retry leaked forbidden token %q: %s", forbidden, r2.Params)
			}
		}
		if strings.Count(string(r2.Params), "The previous turn was rejected by an access policy conflict") != 1 {
			t.Errorf("second retry double-wrapped recovery prompt: %s", r2.Params)
		}
		app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-3"}})
		app.answer(r2, map[string]any{"turn": map[string]string{"id": "turn-3"}, "model": "model-primary"})
		app.onThread("turn/completed", map[string]any{"turn": map[string]any{
			"id": "turn-3", "status": "failed",
			"error": map[string]any{"message": "policy_conflict_409 entity=https://docs.example.test/doc/restricted-3"},
		}})
	}()

	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex-relay", "model": "model-primary"}, &started)
	id := started.Session.SessionID

	callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Scan all resources"}, nil)
	final := waitForSessionRow(t, ctx, node, id, func(row proto.Session) bool {
		return row.Status == proto.StatusIdle && strings.Contains(row.TurnError, "restricted-3")
	})
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !strings.Contains(final.TurnError, "policy_conflict_409") {
		t.Fatalf("expected original turn_error after budget exhaustion, got %q", final.TurnError)
	}

	// Wait briefly for the exhausted event callback fired right after turn/completed unlocks r.mu.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		evMu.Lock()
		n := len(recEvents)
		evMu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	evMu.Lock()
	defer evMu.Unlock()
	if len(recEvents) != 3 || recEvents[0].Outcome != assetrecovery.OutcomeRetrying ||
		recEvents[1].Outcome != assetrecovery.OutcomeRetrying || recEvents[2].Outcome != assetrecovery.OutcomeExhausted {
		t.Fatalf("unexpected recovery event sequence: %+v", recEvents)
	}
}

func TestRestrictedAssetRecoveryRespectsDisabledSwitchAndNonMatchingErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		policy  *launchpolicy.RestrictedAssetRecovery
		errText string
	}{
		{
			name:    "unconfigured launcher",
			policy:  nil,
			errText: "HTTP 409 Conflict: policy_conflict_409 entity=https://docs.example.test/doc/restricted-1",
		},
		{
			name: "explicitly disabled launcher",
			policy: &launchpolicy.RestrictedAssetRecovery{
				Enabled:       false,
				ErrorPatterns: []string{`policy_conflict_409`},
			},
			errText: "HTTP 409 Conflict: policy_conflict_409 entity=https://docs.example.test/doc/restricted-1",
		},
		{
			name: "enabled launcher with non-matching error",
			policy: &launchpolicy.RestrictedAssetRecovery{
				Enabled:       true,
				ErrorPatterns: []string{`policy_conflict_409`},
			},
			errText: "HTTP 502 Bad Gateway: upstream temporary outage",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()

			node, app, _ := companionWithRecovery(t, ctx, recoveryFixtureOpts{
				policy: tc.policy,
				onEvent: func(ev assetrecovery.Event) {
					t.Errorf("unexpected recovery event for %s: %+v", tc.name, ev)
				},
			})
			done := make(chan struct{})
			go func() {
				defer close(done)
				app.startedThread()
				t1 := app.receive("turn/start")
				app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-1"}})
				app.answer(t1, map[string]any{"turn": map[string]string{"id": "turn-1"}})
				app.onThread("turn/completed", map[string]any{"turn": map[string]any{
					"id": "turn-1", "status": "failed",
					"error": map[string]any{"message": tc.errText},
				}})
			}()

			var started struct{ Session proto.Session }
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex-relay"}, &started)
			id := started.Session.SessionID
			callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Run task"}, nil)

			row := waitForSessionRow(t, ctx, node, id, func(r proto.Session) bool {
				return r.Status == proto.StatusIdle && r.TurnError == tc.errText
			})
			if row.TurnError != tc.errText {
				t.Fatalf("TurnError = %q, want %q", row.TurnError, tc.errText)
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestRestrictedAssetRecoveryReadsLocalLauncherFileAndSupportsInterrupt(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	cfgPath := filepath.Join(root, launchpolicy.Filename)
	cfgBody := `{
		"codex-relay": {
			"restricted_asset_recovery": {
				"enabled": true,
				"error_patterns": ["policy_conflict_409"],
				"entity_patterns": ["entity=([^\\s,;]+)"],
				"max_retries": 1
			}
		}
	}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	rollbackArrived := make(chan Message, 1)
	cancelled := make(chan assetrecovery.Event, 1)
	node, app, _ := companionWithRecovery(t, ctx, recoveryFixtureOpts{
		resolvePolicy: func(launcher string) (launchpolicy.RestrictedAssetRecovery, bool, error) {
			return launchpolicy.ReadRestrictedAssetRecovery(root, launcher)
		},
		onEvent: func(ev assetrecovery.Event) {
			cancelled <- ev
		},
	})

	go func() {
		app.startedThread()
		t1 := app.receive("turn/start")
		app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-1"}})
		app.answer(t1, map[string]any{"turn": map[string]string{"id": "turn-1"}})
		app.onThread("turn/completed", map[string]any{"turn": map[string]any{
			"id": "turn-1", "status": "failed",
			"error": map[string]any{"message": "policy_conflict_409 entity=https://docs.example.test/doc/restricted-9"},
		}})
		// Hold thread/rollback open so the caller can interrupt mid-recovery.
		rollbackArrived <- app.receive("thread/rollback")
	}()

	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex-relay"}, &started)
	id := started.Session.SessionID
	callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Read docs"}, nil)

	select {
	case <-rollbackArrived:
	case <-ctx.Done():
		t.Fatal("rollback did not start from launcher-environment.json config")
	}

	callFixture(t, ctx, node, "session.interrupt", map[string]string{"session_id": id}, nil)
	row := waitForSessionRow(t, ctx, node, id, func(r proto.Session) bool { return r.Status == proto.StatusIdle })
	if row.Status != proto.StatusIdle {
		t.Fatalf("status after interrupt = %q", row.Status)
	}
	select {
	case ev := <-cancelled:
		if ev.Outcome != assetrecovery.OutcomeCancelled {
			t.Fatalf("interrupt recovery event = %+v, want cancelled", ev)
		}
	case <-ctx.Done():
		t.Fatal("missing cancelled recovery event")
	}
}

func TestRestrictedAssetRecoverySurfacesOriginalErrorWhenCleanThreadFallbackFails(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	failedEv := make(chan assetrecovery.Event, 1)
	node, app, _ := companionWithRecovery(t, ctx, recoveryFixtureOpts{
		policy: &launchpolicy.RestrictedAssetRecovery{
			Enabled:        true,
			ErrorPatterns:  []string{`policy_conflict_409`},
			EntityPatterns: []string{`entity=([^\s,;]+)`},
			MaxRetries:     1,
		},
		onEvent: func(ev assetrecovery.Event) { failedEv <- ev },
	})

	origErr := "HTTP 409 Conflict: policy_conflict_409 entity=https://docs.example.test/doc/restricted-fail"
	go func() {
		app.startedThread()
		t1 := app.receive("turn/start")
		app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-1"}})
		app.answer(t1, map[string]any{"turn": map[string]string{"id": "turn-1"}})
		app.onThread("turn/completed", map[string]any{"turn": map[string]any{
			"id": "turn-1", "status": "failed",
			"error": map[string]any{"message": origErr},
		}})
		rb := app.receive("thread/rollback")
		app.write(map[string]any{"id": rb.ID, "error": map[string]any{"code": -32601, "message": "rollback unsupported"}})
		cs := app.receive("thread/start")
		app.write(map[string]any{"id": cs.ID, "error": map[string]any{"code": -32000, "message": "thread start failed"}})
	}()

	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex-relay"}, &started)
	id := started.Session.SessionID
	callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Run audit"}, nil)

	row := waitForSessionRow(t, ctx, node, id, func(r proto.Session) bool {
		return r.Status == proto.StatusIdle && r.TurnError == origErr
	})
	if row.TurnError != origErr {
		t.Fatalf("TurnError = %q, want %q", row.TurnError, origErr)
	}
	select {
	case ev := <-failedEv:
		if ev.Outcome != assetrecovery.OutcomeFailed || ev.Strategy != assetrecovery.StrategyCleanThread {
			t.Fatalf("unexpected failed event: %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("missing failed recovery event")
	}
}

func TestRestrictedAssetRecoveryDefangsURLAndExcludesLoopbackProxyOnCleanRetry(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var recEvents []assetrecovery.Event
	var evMu sync.Mutex
	node, app, _ := companionWithRecovery(t, ctx, recoveryFixtureOpts{
		policy: &launchpolicy.RestrictedAssetRecovery{
			Enabled:        true,
			ErrorPatterns:  []string{`409\s+Conflict`},
			EntityPatterns: []string{`https?://[^\s"',}]+`},
			MaxRetries:     2,
		},
		onEvent: func(ev assetrecovery.Event) {
			evMu.Lock()
			recEvents = append(recEvents, ev)
			evMu.Unlock()
		},
	})

	conflictErr := `unexpected status 409 Conflict: {"error":{"message":"restricted document https://docs.example.invalid/docx/DocTokenAbCdEfGhIjKlMn9x8y is not allowed"}}, url: http://127.0.0.1:8790/v1/responses`
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.answer(app.receive("initialize"), map[string]any{})
		app.receive("initialized")
		app.answer(app.receive("thread/start"), map[string]any{
			"thread": map[string]string{"id": "thread-orig"},
			"model":  "model-primary",
		})

		t1 := app.receive("turn/start")
		app.event("turn/started", map[string]any{"threadId": "thread-orig", "turn": map[string]string{"id": "turn-1"}})
		app.answer(t1, map[string]any{"turn": map[string]string{"id": "turn-1"}, "model": "model-primary"})
		app.event("error", map[string]any{
			"threadId":  "thread-orig",
			"turnId":    "turn-1",
			"willRetry": false,
			"error":     map[string]any{"message": conflictErr},
		})
		app.event("turn/completed", map[string]any{
			"threadId": "thread-orig",
			"turn": map[string]any{
				"id":     "turn-1",
				"status": "failed",
				"error":  map[string]any{"message": conflictErr},
			},
		})

		// Force fallback to clean thread to exercise the clean-thread retry prompt path.
		rb := app.receive("thread/rollback")
		app.write(map[string]any{"id": rb.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})

		cs := app.receive("thread/start")
		app.event("thread/started", map[string]any{"thread": map[string]string{"id": "thread-clean"}})
		app.answer(cs, map[string]any{"thread": map[string]string{"id": "thread-clean"}, "model": "model-primary"})

		retry := app.receive("turn/start")
		var retryParams struct {
			ThreadID string `json:"threadId"`
			Input    []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(retry.Params, &retryParams); err != nil {
			t.Errorf("unmarshal retry params: %v", err)
		}
		if retryParams.ThreadID != "thread-clean" || len(retryParams.Input) == 0 {
			t.Errorf("unexpected clean retry target/input: %+v", retryParams)
		} else {
			prompt := retryParams.Input[0].Text
			for _, want := range []string{
				`<persona-context kind="restricted_assets">`,
				"redacted resource (type=docx, tail=...9x8y)",
				"skip reading that file directly",
			} {
				if !strings.Contains(prompt, want) {
					t.Errorf("clean retry prompt missing %q:\n%s", want, prompt)
				}
			}
			for _, forbidden := range []string{
				"https://docs.example.invalid/docx/DocTokenAbCdEfGhIjKlMn9x8y",
				"https://docs.example.invalid",
				"docs.example.invalid",
				"DocTokenAbCdEfGhIjKlMn9x8y",
				"http://127.0.0.1:8790/v1/responses",
				"127.0.0.1",
				"8790",
				"/v1/responses",
			} {
				if strings.Contains(prompt, forbidden) {
					t.Errorf("clean retry prompt leaked forbidden token %q:\n%s", forbidden, prompt)
				}
			}
		}

		app.event("turn/started", map[string]any{"threadId": "thread-clean", "turn": map[string]string{"id": "turn-retry-1"}})
		app.answer(retry, map[string]any{"turn": map[string]string{"id": "turn-retry-1"}, "model": "model-primary"})
		app.event("item/completed", map[string]any{"threadId": "thread-clean", "turnId": "turn-retry-1", "item": map[string]string{
			"type": "agentMessage", "id": "a-retry-1", "text": "Clean retry succeeded without 409 loop.",
		}})
		app.event("turn/completed", map[string]any{"threadId": "thread-clean", "turn": map[string]string{"id": "turn-retry-1", "status": "completed"}})
	}()

	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex-relay", "model": "model-primary"}, &started)
	id := started.Session.SessionID

	callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "Inspect local test fixtures and summarize"}, nil)
	final := waitForSessionRow(t, ctx, node, id, func(r proto.Session) bool {
		return r.Status == proto.StatusIdle && strings.Contains(r.LastText, "Clean retry succeeded without 409 loop.")
	})
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if final.SourceThreadID != "thread-clean" || final.TurnError != "" {
		t.Fatalf("final session mismatch: %+v", final)
	}

	var history struct{ Items []proto.Item }
	callFixture(t, ctx, node, "session.items", map[string]string{"session_id": id}, &history)
	sawNotice := false
	for _, it := range history.Items {
		if it.Facets != nil && it.Facets.Notice != nil && it.Facets.Notice.Args["reason"] == "restricted_asset_recovery" {
			sawNotice = it.Facets.Notice.Args["skipped_count"] == "1" && it.Facets.Notice.Args["strategy"] == assetrecovery.StrategyCleanThread
		}
	}
	if !sawNotice {
		t.Fatalf("expected recovery notice with skipped_count=1 (excluding loopback proxy); items=%+v", history.Items)
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(recEvents) != 1 || recEvents[0].EntityCount != 1 || recEvents[0].Strategy != assetrecovery.StrategyCleanThread || recEvents[0].Outcome != assetrecovery.OutcomeRetrying {
		t.Fatalf("unexpected recovery events: %+v", recEvents)
	}
}
