package assetrecovery

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestMatcherExtractsAndDeduplicatesRestrictedEntities(t *testing.T) {
	t.Parallel()
	matcher, err := Compile(Config{
		Enabled:       true,
		ErrorPatterns: []string{`409\s+Conflict`, `policy_conflict_409`},
		EntityPatterns: []string{
			`entity=([^\s,;]+)`,
			`https://docs\.example\.test/doc/[A-Za-z0-9_-]+`,
		},
		MaxRetries: 2,
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if matcher.MaxRetries() != 2 {
		t.Fatalf("MaxRetries = %d, want 2", matcher.MaxRetries())
	}

	if _, ok := matcher.Match("HTTP 500 Internal Server Error"); ok {
		t.Fatal("non-matching error unexpectedly matched")
	}

	errText := "HTTP 409 Conflict: policy_conflict_409 entity=https://docs.example.test/doc/restricted-1, " +
		"duplicate=https://docs.example.test/doc/restricted-1 and entity=doc-restricted-2"
	entities, ok := matcher.Match(errText)
	if !ok {
		t.Fatal("expected 409 conflict to match")
	}
	want := []string{
		"redacted resource (type=doc, tail=...ed-1)",
		"redacted identifier (tail=...ed-2)",
	}
	if !slices.Equal(entities, want) {
		t.Fatalf("entities = %v, want %v", entities, want)
	}
	for _, got := range entities {
		for _, forbidden := range []string{"https://", "docs.example.test", "restricted-1", "doc-restricted-2"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("defanged entity %q leaked forbidden token %q", got, forbidden)
			}
		}
	}
}

func TestMatcherDefangsURLsAndFiltersLoopbackAndRequestTargetSuffixes(t *testing.T) {
	t.Parallel()
	matcher, err := Compile(Config{
		Enabled:        true,
		ErrorPatterns:  []string{`409\s+Conflict`, `policy_conflict_409`},
		EntityPatterns: []string{`https?://[^\s"',}]+`},
		MaxRetries:     2,
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	errText := `unexpected status 409 Conflict: {"error":{"message":"access denied for https://docs.example.invalid/docx/DocTokenAbCdEfGhIjKlMn9x8y?from=share#top\" and https://docs.example.invalid/wiki/WikiToken4321/edit"}}, url: http://127.0.0.1:8790/v1/responses` + "\n" +
		`error sending request for url (http://[::1]:8790/v1/responses): policy_conflict_409 http://localhost:8790/v1/responses http://0.0.0.0:8790/v1/responses, url: https://relay.example.invalid/v1/responses, request id: req-123`

	entities, ok := matcher.Match(errText)
	if !ok {
		t.Fatal("expected 409 conflict to match")
	}
	want := []string{
		"redacted resource (type=docx, tail=...9x8y)",
		"redacted resource (type=wiki, tail=...4321)",
	}
	if !slices.Equal(entities, want) {
		t.Fatalf("entities = %v, want %v", entities, want)
	}

	var tracker Tracker
	tracker.RecordUserInput("Audit repository docs including https://docs.example.invalid/docx/DocTokenAbCdEfGhIjKlMn9x8y?from=copy.", nil)
	decision := tracker.EvaluateFailure(matcher, errText)
	if !decision.Matched || !decision.Retry || !slices.Equal(decision.Entities, want) {
		t.Fatalf("unexpected decision = %+v", decision)
	}

	prompt := tracker.BuildRetryPrompt(true, decision.Entities)
	for _, wantSub := range []string{
		`<persona-context kind="restricted_assets">`,
		"redacted resource (type=docx, tail=...9x8y)",
		"redacted resource (type=wiki, tail=...4321)",
		"skip reading that file directly",
	} {
		if !strings.Contains(prompt, wantSub) {
			t.Fatalf("clean retry prompt missing %q:\n%s", wantSub, prompt)
		}
	}
	for _, forbidden := range []string{
		"https://docs.example.invalid/docx/DocTokenAbCdEfGhIjKlMn9x8y",
		"https://docs.example.invalid",
		"docs.example.invalid",
		"DocTokenAbCdEfGhIjKlMn9x8y",
		"WikiToken4321",
		"127.0.0.1",
		"localhost",
		"::1",
		"0.0.0.0",
		"8790",
		"relay.example.invalid",
		"/v1/responses",
		"from=copy",
	} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("clean retry prompt leaked forbidden token %q:\n%s", forbidden, prompt)
		}
	}

	// An error carrying only a loopback gateway URL still triggers fallback recovery
	// without emitting any loopback address in the skip list.
	loopbackOnly := "unexpected status 409 Conflict: policy_conflict_409, url: http://127.0.0.1:8790/v1/responses"
	loopbackEntities, matched := matcher.Match(loopbackOnly)
	if !matched {
		t.Fatal("expected loopback-only 409 error to match error pattern")
	}
	if len(loopbackEntities) != 0 {
		t.Fatalf("loopback-only error unexpectedly extracted entities: %v", loopbackEntities)
	}
}

func TestTrackerAccumulatesBlockedEntitiesAndEnforcesRetryLimit(t *testing.T) {
	t.Parallel()
	matcher, err := Compile(Config{
		Enabled:        true,
		ErrorPatterns:  []string{`policy_conflict_409`},
		EntityPatterns: []string{`entity=([^\s,;]+)`},
		MaxRetries:     2,
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	var tracker Tracker
	tracker.RecordUserInput("Initial audit task", []proto.Image{{Mime: "image/png", Data: "YQ=="}})
	tracker.AppendUserInput("Also check permitted appendix", nil)

	first := tracker.EvaluateFailure(matcher, "policy_conflict_409 entity=https://docs.example.test/doc/restricted-1")
	if !first.Matched || !first.Retry || first.Exhausted || first.Attempt != 1 || first.MaxRetries != 2 {
		t.Fatalf("first decision = %+v", first)
	}
	if !slices.Equal(first.Entities, []string{"redacted resource (type=doc, tail=...ed-1)"}) {
		t.Fatalf("first entities = %v", first.Entities)
	}

	tracker.NoteTurnStarted()
	tracker.NoteTurnErrorDetail("policy_conflict_409 entity=https://docs.example.test/doc/restricted-2")
	second := tracker.EvaluateFailure(matcher, "")
	if !second.Matched || !second.Retry || second.Exhausted || second.Attempt != 2 {
		t.Fatalf("second decision = %+v", second)
	}
	wantCombined := []string{
		"redacted resource (type=doc, tail=...ed-1)",
		"redacted resource (type=doc, tail=...ed-2)",
	}
	if !slices.Equal(second.Entities, wantCombined) {
		t.Fatalf("second entities = %v, want %v", second.Entities, wantCombined)
	}

	third := tracker.EvaluateFailure(matcher, "policy_conflict_409 entity=https://docs.example.test/doc/restricted-3")
	if !third.Matched || third.Retry || !third.Exhausted || third.Attempt != 2 {
		t.Fatalf("third decision = %+v, want exhausted without retry", third)
	}

	prompt := tracker.BuildRetryPrompt(true, second.Entities)
	if !strings.Contains(prompt, "Initial audit task") ||
		!strings.Contains(prompt, "Also check permitted appendix") ||
		!strings.Contains(prompt, "redacted resource (type=doc, tail=...ed-1)") ||
		!strings.Contains(prompt, "redacted resource (type=doc, tail=...ed-2)") {
		t.Fatalf("unexpected retry prompt:\n%s", prompt)
	}
	for _, forbidden := range []string{"https://docs.example.test", "docs.example.test", "restricted-1", "restricted-2"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("retry prompt leaked %q:\n%s", forbidden, prompt)
		}
	}
	if len(tracker.ActiveImages()) != 1 {
		t.Fatalf("ActiveImages = %d, want 1", len(tracker.ActiveImages()))
	}

	// Clean turn completion resets the retry budget for future turns.
	tracker.NoteTurnSucceeded()
	afterSuccess := tracker.EvaluateFailure(matcher, "policy_conflict_409 entity=https://docs.example.test/doc/restricted-4")
	if !afterSuccess.Retry || afterSuccess.Attempt != 1 {
		t.Fatalf("after success decision = %+v", afterSuccess)
	}
}

func TestRollbackValidChecksThreadAndRemovedTurn(t *testing.T) {
	t.Parallel()
	if !RollbackValid("t-1", "t-1", "turn-2", []string{"turn-1", "turn-2"}, []string{"turn-1"}) {
		t.Fatal("expected valid prefix rollback")
	}
	if !RollbackValid("t-1", "t-1", "turn-1", []string{"turn-1"}, nil) {
		t.Fatal("expected valid rollback of sole turn")
	}
	if RollbackValid("t-1", "t-2", "turn-2", []string{"turn-1", "turn-2"}, []string{"turn-1"}) {
		t.Fatal("mismatched thread must fail")
	}
	if RollbackValid("t-1", "t-1", "turn-2", []string{"turn-1", "turn-2"}, []string{"turn-1", "turn-2"}) {
		t.Fatal("retaining failed turn must fail")
	}
	if RollbackValid("t-1", "t-1", "turn-2", []string{"turn-1", "turn-2"}, []string{"other-turn"}) {
		t.Fatal("divergent retained turn must fail")
	}
}

func TestExecutePrefersRollbackAndFallsBackToCleanThread(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cleanStarted := false
	sentThread := ""
	res := Execute(ctx, "thread-1", Operations{
		Rollback: func(context.Context) error { return nil },
		StartCleanThread: func(context.Context) (string, error) {
			cleanStarted = true
			return "thread-2", nil
		},
		SendRetry: func(_ context.Context, strategy, threadID string) error {
			if strategy != StrategyRollback {
				t.Errorf("strategy = %q, want %q", strategy, StrategyRollback)
			}
			sentThread = threadID
			return nil
		},
	})
	if res.Outcome != OutcomeRetrying || res.Strategy != StrategyRollback || sentThread != "thread-1" || cleanStarted {
		t.Fatalf("rollback success result = %+v, sentThread=%q, cleanStarted=%v", res, sentThread, cleanStarted)
	}

	res = Execute(ctx, "thread-1", Operations{
		Rollback:         func(context.Context) error { return errors.New("unsupported") },
		StartCleanThread: func(context.Context) (string, error) { return "thread-clean", nil },
		SendRetry: func(_ context.Context, strategy, threadID string) error {
			if strategy != StrategyCleanThread || threadID != "thread-clean" {
				t.Errorf("fallback send got strategy=%q thread=%q", strategy, threadID)
			}
			return nil
		},
	})
	if res.Outcome != OutcomeRetrying || res.Strategy != StrategyCleanThread || res.ThreadID != "thread-clean" {
		t.Fatalf("clean-thread fallback result = %+v", res)
	}

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	res = Execute(cancelledCtx, "thread-1", Operations{
		Rollback: func(context.Context) error { return context.Canceled },
		StartCleanThread: func(context.Context) (string, error) {
			t.Fatal("cancelled recovery must not start a clean thread")
			return "", nil
		},
	})
	if res.Outcome != OutcomeCancelled {
		t.Fatalf("cancelled result = %+v", res)
	}

	notice := NoticeItem(time.Unix(1000, 0), "codex", StrategyRollback, 1, 2, 1)
	if notice.Facets == nil || notice.Facets.Notice == nil || notice.Facets.Notice.Code != proto.NoticeCodeRetrying ||
		notice.Facets.Notice.Args["strategy"] != StrategyRollback || notice.Facets.Notice.Args["skipped_count"] != "1" {
		t.Fatalf("unexpected notice item: %+v", notice)
	}
}
