package agentnaming

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The beginning of an instruction is never a name, whoever wrote it, and the scope a peer was started with is one.
func TestNameIsNeverTheBeginningOfAnInstruction(t *testing.T) {
	t.Parallel()
	for title, want := range map[string]string{
		"Reply in English. You are **the release lead** of":     "",
		"You are the reviewer of the export":                    "",
		"◐ 你是导出任务的审查人":                                          "",
		"请先阅读 /work/README.md":                                  "",
		"(Persona: this message comes from your peer":           "",
		"The managed input turn limit is 1. This opening":       "",
		"Assigned scope Server only, in this checkout: /work/a": "Server only",
		"Assigned scope web/ only, plus the style guide":        "web/ only",
		"Assigned scope 只改服务端，不动网页":                             "只改服务端",
		"Assigned scope You are the reviewer":                   "",
		"Assigned scope /work/app":                              "",
		"Reply in thread support":                               "Reply in thread support",
		"请求重试与限流":                                               "请求重试与限流",
		"任务：导出加时区":                                              "任务：导出加时区",
		"/loop timers after a restart":                          "/loop timers after a restart",
		"Repair cache eviction":                                 "Repair cache eviction",
		"":                                                      "",
	} {
		if got := Name(title); got != want {
			t.Errorf("Name(%q) = %q, want %q", title, got, want)
		}
	}
}

// A to-do's copy of an Agent's title: what stands in for a name, before the first message or for want of a better one, never takes
// the place of a name; a name takes that of anything, and its owner's word is one whatever it begins with.
func TestSnapshotKeepsTheNameAnAgentWasGiven(t *testing.T) {
	t.Parallel()
	first := func(title string) proto.Session {
		return proto.Session{Title: title, TitleSource: proto.TitleSourcePrompt}
	}
	owners := func(title string) proto.Session {
		return proto.Session{Title: title, TitleManual: true, TitleSource: proto.TitleSourceManual}
	}
	for _, c := range []struct {
		name, kept string
		now        proto.Session
		want       string
	}{
		{"the prompt it was started with", "Server review", first("Assigned scope Server only, in this che…"), "Server review"},
		{"the prompt by a computer that does not say so", "Server review", proto.Session{Title: "You are the reviewer"}, "Server review"},
		{"a short first message", "Server review", first("look at the build"), "Server review"},
		{"a first message where there was no name", "", first("look at the build"), "look at the build"},
		{"a first message where a prompt was kept before", "Reply in English. You are", first("look at the build"), "look at the build"},
		{"the name its CLI gave it", "Server review", proto.Session{Title: "Repair cache eviction", TitleSource: proto.TitleSourceRuntime}, "Repair cache eviction"},
		{"no title", "Server review", proto.Session{}, "Server review"},
		{"what its CLI is called", "Server review", proto.Session{Title: "Claude Code"}, "Server review"},
		{"its folder", "Server review", proto.Session{Title: "app", Cwd: "/code/app", TitleSource: proto.TitleSourceRuntime}, "Server review"},
		{"its folder, where there was no better one", "Claude Code", proto.Session{Title: "Repair cache", Cwd: "/code/app"}, "Repair cache"},
		{"the scope in a prompt nobody says is one", "Server review", proto.Session{Title: "Assigned scope Server only, in this che…"}, "Server review"},
		{"a command nobody says is a first message", "Server review", proto.Session{Title: "/loop 5m look at the build"}, "Server review"},
		{"its owner's word", "Server review", owners("任务：导出加时区"), "任务：导出加时区"},
		{"a spinner at another turn", "Server review", proto.Session{Title: "◓ Server review", TitleSource: proto.TitleSourceRuntime}, "Server review"},
	} {
		got := Snapshot(c.kept, c.now)
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if again := Snapshot(got, c.now); again != got { // a computer sends its list every few seconds
			t.Errorf("%s: %q, and %q the next time", c.name, got, again)
		}
	}
}

func TestACollaboratorIsCalledByItsPlaceUntilItHasAName(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ given, stored, native, want string }{
		{"", "Assigned scope Server only, in this che…", "", "协作 2 · Server only"},
		{"", "Reply in English. You are **the lead", "You are the lead", "协作 2"},
		{"", "Reply in English. You are **the lead", "Server review", "协作 2 · Server review"},
		{"Server review", "What its CLI calls it", "What its CLI calls it", "协作 2 · Server review"},
		{"", "The task", "The task", "协作 2"},
		{"", "app", "Claude Code", "协作 2"},
	} {
		if got := CollaborationTitle(i18n.ZhHans, 2, "The task", "/code/app", c.given, c.stored, c.native); got != c.want {
			t.Errorf("given %q, stored %q, native %q: %q, want %q", c.given, c.stored, c.native, got, c.want)
		}
	}
}

// A peer nobody titled goes by what it was given to do, until its CLI has a title.
func TestADerivedNameStandsUntilThereIsATitle(t *testing.T) {
	t.Parallel()
	derived, given := Record{DerivedTitle: "Look at the letters"}, Record{InitialTitle: "Letters", DerivedTitle: "Look at the letters"}
	for _, c := range []struct {
		record Record
		now    proto.Session
		want   string
	}{
		{derived, proto.Session{Title: "Look at the letters of last week. Then so…", TitleSource: proto.TitleSourcePrompt}, "Look at the letters"},
		{derived, proto.Session{Title: "app", Cwd: "/code/app"}, "Look at the letters"},
		{derived, proto.Session{Title: "14 letters are doubles", TitleSource: proto.TitleSourceRuntime}, ""},
		{given, proto.Session{Title: "14 letters are doubles", TitleSource: proto.TitleSourceRuntime}, "Letters"},
	} {
		if got, _ := Display(c.record, c.now); got != c.want {
			t.Errorf("%+v, now %q: %q, want %q", c.record, c.now.Title, got, c.want)
		}
	}
}
