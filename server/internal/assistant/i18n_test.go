package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The assistant's texts for people follow the hub's user language (hello's locale, AGENTS/protocol/i18n.md); a hub that says
// none keeps them Chinese, as they were.
func TestLangFollowsHello(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub()
	s := newStorelessService(t, f)
	if got := s.lang(ctx); got != i18n.ZhHans {
		t.Fatalf("no locale: %q", got)
	}
	f.mu.Lock()
	f.hello.Locale = "en"
	f.mu.Unlock()
	if got := s.lang(ctx); got != i18n.En {
		t.Fatalf("en: %q", got)
	}
	f.mu.Lock()
	f.hello.Locale = "fr" // not one of ours: the default
	f.mu.Unlock()
	if got := s.lang(ctx); got != i18n.ZhHans {
		t.Fatalf("fr: %q", got)
	}
}

// A card's record reads in the language it is given; none is Chinese.
func TestAnsweredInLanguage(t *testing.T) {
	yes, no := true, false
	plan := proto.Interaction{Kind: proto.IxPlan, Plan: "Step one"}
	if got := answeredItems(i18n.En, plan, proto.Resolution{Approve: &yes, Mode: "acceptEdits", Always: true}); len(got) != 1 ||
		got[0].Question != "Approve this plan?\n\nStep one" || got[0].Answer != "Approved · Accept edits automatically · Don’t ask again for these" {
		t.Fatalf("en plan = %+v", got)
	}
	perm := proto.Interaction{Kind: proto.IxPermission, ToolName: "mcp__persona__mail_send",
		Fields: []proto.Field{{Key: "pw", Label: "Password", Secret: true}}}
	if got := answeredItems(i18n.En, perm, proto.Resolution{Allow: &yes, Values: map[string]string{"pw": "hunter2"}}); len(got) != 1 ||
		got[0].Question != "Use Persona · mail send" || got[0].Answer != "Approved\nPassword: (filled in, not saved)" {
		t.Fatalf("en permission = %+v", got)
	}
	if got := resolutionAnswer(i18n.En, perm, proto.Resolution{Allow: &no, Message: "later"}); got != "Denied: later" {
		t.Fatalf("en denied = %q", got)
	}
	if got := resolutionAnswer("", perm, proto.Resolution{Dismiss: true}); got != "忽略了" {
		t.Fatalf("default dismissed = %q", got)
	}
}

// The manager's own cards are in the user's language, and their answers are read back in any language.
func TestWorkCardsInLanguage(t *testing.T) {
	w, _, _ := triageRules(proto.Session{Status: proto.StatusDone, TurnError: "OAuth token has expired"}, time.UTC, i18n.En)
	if w == nil || len(w.Questions) != 1 || w.Questions[0].Options[0].Label != "I’ve handled it, continue" || w.Questions[0].Options[1].Label != "Pause task" ||
		!strings.HasPrefix(w.Line, "Model service error: ") {
		t.Fatalf("en card = %+v", w)
	}
	w, _, _ = triageRules(proto.Session{Status: proto.StatusDone, TurnError: "OAuth token has expired"}, time.UTC, "")
	if w.Questions[0].Options[1].Label != "暂停该任务" {
		t.Fatalf("default card = %+v", w)
	}
	for _, a := range []string{"Leave it", answerSkip, "Pause task", "暂停该任务"} {
		if got := canonicalAnswer(a); got != answerSkip {
			t.Errorf("canonicalAnswer(%q) = %q", a, got)
		}
	}
	for _, a := range []string{"Fixed, go on", answerHandled, "I’ve handled it, continue", "我已处理，继续"} {
		if got := canonicalAnswer(a); got != answerHandled {
			t.Errorf("canonicalAnswer(%q) = %q", a, got)
		}
	}
	for _, a := range []string{"Try again", answerRetry, "Retry once", "重试一次"} {
		if got := canonicalAnswer(a); got != answerRetry {
			t.Errorf("canonicalAnswer(%q) = %q", a, got)
		}
	}
	if got := canonicalAnswer("something else"); got != "something else" {
		t.Errorf("free text = %q", got)
	}
}

// A dispatched plan's start-failure push reads in the user's language.
func TestPlanStartFailedPushInLanguage(t *testing.T) {
	s, f := newTaskService(t)
	setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = "main1", "box" })
	f.mu.Lock()
	f.hello.Locale = "en"
	f.devices = []Device{{ID: "box", Name: "Workstation", Online: false}}
	f.mu.Unlock()
	if _, err := s.toolTaskPlan(context.Background(), "side1", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "english start_failed push", func() bool {
		p := f.pushed()
		return len(p) == 1 && strings.Contains(p[0].Title, "couldn’t be started")
	})
}

// An app's request relayed to the assistant gets an i18n error in its Accept-Language, else the user's; with
// neither, Chinese.
func TestRelayedErrorLanguage(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-schedule.gone"))
	})
	errorOf := func(header map[string][]string, fallback func(context.Context) i18n.Lang) string {
		res, err := serveHTTP(context.Background(), h, assistantwire.HTTPRequest{Method: "GET", Path: "/x", Header: header}, fallback)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(res.Body, &body)
		return body.Error
	}
	en := func(context.Context) i18n.Lang { return i18n.En }
	if got := errorOf(map[string][]string{"Accept-Language": {"zh-Hans"}}, en); got != "这个定时任务已经不在了" {
		t.Fatalf("zh-Hans = %q", got)
	}
	if got := errorOf(nil, en); got != "This scheduled task no longer exists" {
		t.Fatalf("user's en = %q", got)
	}
	if got := errorOf(nil, nil); got != "这个定时任务已经不在了" {
		t.Fatalf("default = %q", got)
	}
}

// Supervision's punctuation is a trim set, not UI text: remove trailing stops, preserving diagnostics inside the reason.
func TestTaskFailureNoticePreservesReasonAndLocalizesAdvice(t *testing.T) {
	s, f := newTaskService(t)
	for _, tc := range []struct{ locale, title, stop, advice string }{
		{"en", "“Demo task” couldn’t be started", ". ", "Open the conversation to tap “Retry”, or assign to another computer"},
		{"zh-Hans", "「Demo task」没开起来", "。", "打开对话点『重试』，或换一台电脑再派"},
	} {
		f.mu.Lock()
		f.hello.Locale = tc.locale
		f.mu.Unlock()
		for _, reason := range []struct{ raw, trimmed string }{
			{"  Original。diagnostic.。  ", "Original。diagnostic"},
			{" .。 ", ""},
		} {
			before := len(f.pushed())
			s.notifyTaskFailed(context.Background(), Todo{Title: "Demo task", Origin: "conv9"}, "box", reason.raw)
			pushes := f.pushed()
			if len(pushes) != before+1 {
				t.Fatalf("locale=%q reason=%q: got %d pushes, want %d", tc.locale, reason.raw, len(pushes), before+1)
			}
			p := pushes[before]
			want := tc.advice
			if reason.trimmed != "" {
				want = reason.trimmed + tc.stop + want
			}
			if p.Title != tc.title || p.Body != want {
				t.Fatalf("locale=%q reason=%q: title=%q body=%q, want %q / %q", tc.locale, reason.raw, p.Title, p.Body, tc.title, want)
			}
		}
	}
}
