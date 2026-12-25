package workerror

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestManualErrorCardHasActionableOptionsAndCanonicalMapping(t *testing.T) {
	t.Parallel()
	sess := proto.Session{
		Agent:      "agy",
		AgentLabel: "Antigravity",
		TurnError:  "HTTP 409: Blocked by privacy compliance check",
	}
	zh := ManualErrorWork(i18n.ZhHans, sess)
	if zh.On != proto.WaitUser || len(zh.Questions) != 1 {
		t.Fatalf("manual work = %+v", zh)
	}
	q := zh.Questions[0]
	for _, want := range []string{"Antigravity", "HTTP 409", "非瞬时错误", "当前任务已暂停", "？"} {
		if !strings.Contains(q.Question, want) {
			t.Errorf("manual question %q missing %q", q.Question, want)
		}
	}
	if len(q.Options) != 2 || q.Options[0].Label != "我已处理，继续" || q.Options[0].Description == "" ||
		q.Options[1].Label != "暂停该任务" || q.Options[1].Action != proto.QuestionOptionDefer {
		t.Fatalf("manual options = %+v", q.Options)
	}
	if got := CanonicalAction("重试一次"); got != "retry" {
		t.Errorf("CanonicalAction(重试一次) = %q", got)
	}
	if got := CanonicalAction("我已处理，继续"); got != "handled" {
		t.Errorf("CanonicalAction(我已处理，继续) = %q", got)
	}
	if got := CanonicalAction("暂停该任务"); got != "skip" {
		t.Errorf("CanonicalAction(暂停该任务) = %q", got)
	}
	if got := DeferredLine(i18n.ZhHans, []string{"暂停该任务"}); got != "你暂停了该任务" {
		t.Errorf("DeferredLine = %q", got)
	}
	if got := DeferredLine(i18n.En, []string{"Pause task"}); got != "You paused this task" {
		t.Errorf("DeferredLine en = %q", got)
	}
}

func TestLegacyAgyFallbackAndTransientClassification(t *testing.T) {
	t.Parallel()
	fallback := proto.Session{
		Agent:         "agy",
		TurnErrorCode: "agy_turn_failed",
		TurnError:     i18n.T(i18n.ZhHans, "rpc-errors.agy_turn_failed"),
	}
	if !LegacyTransientTurnError(fallback) {
		t.Fatal("legacy opaque agy_turn_failed must qualify for transient retry")
	}
	perm := proto.Session{
		Agent:         "agy",
		TurnErrorCode: "agy_turn_failed",
		TurnError:     "HTTP 409: privacy compliance check failed",
	}
	if LegacyTransientTurnError(perm) || TransientError(perm.TurnError) {
		t.Fatal("HTTP 409 permanent failure must not be treated as transient")
	}
	for _, transient := range []string{
		"UNAVAILABLE: 503 Service Unavailable",
		"DEADLINE_EXCEEDED: context deadline exceeded",
		"INTERNAL: internal server error",
		"The stream was interrupted: unexpected EOF",
	} {
		if !TransientError(transient) {
			t.Errorf("TransientError(%q) = false, want true", transient)
		}
	}
}

func TestAnImageLimitCardAsksForASuccessorInsteadOfAContinue(t *testing.T) {
	t.Parallel()
	sess := proto.Session{AgentLabel: "Antigravity", TurnErrorCode: proto.TurnErrorImagesTooLarge,
		TurnError: "mediaresolve: request inline media budget exceeded (25165824)"}
	w := ManualErrorWork(i18n.En, sess)
	if len(w.Questions) != 1 || len(w.Questions[0].Options) != 1 || w.Questions[0].Options[0].Action != proto.QuestionOptionDefer {
		t.Fatalf("image-limit card = %+v", w)
	}
	if q := w.Questions[0].Question; !strings.Contains(q, "summary") || !strings.Contains(q, "inline media budget") {
		t.Fatalf("image-limit question = %q", q)
	}
}
