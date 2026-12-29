package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/replylang"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// setReplyLanguage saves the reply-language setting through the registry's own field, as persona_settings does.
func setReplyLanguage(t *testing.T, s *Service, value string) {
	t.Helper()
	ctx := context.Background()
	for _, f := range s.profileFields() {
		if f.Key != "assistant.reply_language" {
			continue
		}
		raw, _ := json.Marshal(value)
		val, err := f.DecodeValue(raw)
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		if err := f.Write(ctx, val); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("assistant.reply_language is not in the registry")
}

// With the setting English and the interface Simplified Chinese, the main rules (answers and compaction) and the
// supervisor role say English; with it empty they say what they said before.
func TestReplyLanguageSettingReachesEveryRuleText(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	f.hello.Locale = "zh-Hans"
	texts := func() (main, supervisor, compact string) {
		return s.standingRules(ctx, "box", false), prompts.RenderTaskLeader(prompts.TaskLeader{Language: s.replyLang(ctx, s.hello(ctx).Locale)}),
			s.contextResult(ctx, ContextParams{}).CompactInstructions
	}
	main0, supervisor0, compact0 := texts()
	for name, got := range map[string]string{"main": main0, "supervisor": supervisor0, "compaction": compact0} {
		if !strings.Contains(got, "Simplified Chinese") {
			t.Errorf("default %s rules: %q", name, got)
		}
	}
	if !strings.Contains(main0, "Reply in Simplified Chinese and follow the user if they clearly switch languages.") {
		t.Error("the default main rules lost their language-switch guidance")
	}

	setReplyLanguage(t, s, "English")
	main1, supervisor1, compact1 := texts()
	for name, got := range map[string]string{"main": main1, "supervisor": supervisor1, "compaction": compact1} {
		if strings.Contains(got, "Simplified Chinese") {
			t.Errorf("%s rules still name Simplified Chinese: %q", name, got)
		}
	}
	for _, want := range []string{"Reply in English.", "Write every compaction summary in English"} {
		if !strings.Contains(main1, want) {
			t.Errorf("main rules lack %q", want)
		}
	}
	if strings.Contains(main1, "follow the user if they clearly switch languages") {
		t.Error("the fixed reply language includes language-switch guidance")
	}
	if !strings.Contains(supervisor1, "Reply in English.") {
		t.Errorf("supervisor rules: %q", supervisor1)
	}
	if len(main1) >= len(main0) {
		t.Error("the main rules did not get shorter with the setting set")
	}

	setReplyLanguage(t, s, "")
	if m, b, c := texts(); m != main0 || b != supervisor0 || c != compact0 {
		t.Error("emptying the setting did not restore the rules")
	}
}

func TestReplyLanguageSettingRefusesOtherValues(t *testing.T) {
	s, _ := newTaskService(t)
	for _, f := range s.profileFields() {
		if f.Key != "assistant.reply_language" {
			continue
		}
		for _, bad := range []string{`"Klingon"`, `null`, `3`} {
			if _, err := f.DecodeValue(json.RawMessage(bad)); err == nil {
				t.Errorf("%s was accepted", bad)
			}
		}
		return
	}
	t.Fatal("assistant.reply_language is not in the registry")
}

// An Agent working on a to-do is told no language to reply in, whatever the interface and the setting say.
func TestAWorkerIsToldNoReplyLanguage(t *testing.T) {
	for _, setting := range append([]string{""}, replylang.Choices...) {
		s, f, _ := taskHandoffTestFixture(t, "claude")
		f.hello.Locale = "zh-Hans"
		setReplyLanguage(t, s, setting)
		got := taskHandoffTestStart(t, s, f)
		if !strings.Contains(got, prompts.RenderTaskWorker()) {
			t.Fatalf("not started as a worker: %q", got)
		}
		for _, language := range replylang.Choices {
			if strings.Contains(got, language) {
				t.Errorf("with the setting %q a worker was told of %s: %q", setting, language, got)
			}
		}
	}
}

// A task that states its reply language gets a supervisor role that names that language, not the setting's.
func TestASupervisorRepliesInTheLanguageItsTaskAsksFor(t *testing.T) {
	for _, c := range []struct{ prompt, criterion, language string }{
		{"Fix it. Write all responses and reports in English only.", "The test passes", "English"},
		{"Fix it.", "All reports are in English", "English"},
		{"Fix it.", "The test passes", "Simplified Chinese"},
	} {
		s, f, _ := taskHandoffTestFixture(t, "claude")
		f.hello.Locale = "zh-Hans"
		task := storedSupervisorTask()
		task.Prompt, task.DoneWhen = c.prompt, []string{c.criterion}
		if got := storedLeaderStart(t, s, f, task); !strings.Contains(got, prompts.RenderTaskLeader(prompts.TaskLeader{Language: c.language, CanPlan: true})) {
			t.Errorf("%q, %q: the supervisor got %q", c.prompt, c.criterion, got)
		}
	}
}
