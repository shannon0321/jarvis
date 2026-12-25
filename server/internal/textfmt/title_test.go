package textfmt

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// longPrompt is an opening prompt of about 2,500 bytes as a source gives it for a title: metadata, a JSON block, then
// the words, in several scripts.
func longPrompt() string {
	var b strings.Builder
	b.WriteString("<environment_context>\n  <cwd>/code/sample</cwd>\n</environment_context>\n")
	b.WriteString("session: s-0001\nmodel: sample-model\n---\n")
	b.WriteString("{\n  \"request_id\": \"req-0001\",\n  \"labels\": [\n    \"nightly\",\n    \"cleanup\"\n  ],\n  \"meta\": {\"a\": 1}\n}\n")
	b.WriteString("\n  整理 夜间 清理 任务的 输出，  并且\t总结每一个失败 🚀 then report back with the list of files that failed and why they did\n")
	for b.Len() < 2500 {
		b.WriteString("更多细节 more detail 🚀 about each failing file goes here.\n")
	}
	return b.String()
}

func TestTitleLineKeepsTheFirstLineOfWordsWithinEightyRunes(t *testing.T) {
	t.Parallel()
	eighty := strings.Repeat("a", 79) + "b"
	cjk := strings.Repeat("中", 100)
	emoji := strings.Repeat("🚀", 79) + "🎉x"
	prompt := longPrompt()
	if len(prompt) < 2500 {
		t.Fatalf("the prompt is %d bytes", len(prompt))
	}
	for _, c := range []struct{ name, in, want string }{
		{"plain", "Fix the parser", "Fix the parser"},
		{"white space", "  Fix \t the  parser \r\n", "Fix the parser"},
		{"heading", "## Release notes\nbody", "Release notes"},
		{"empty", " \n\t\n", ""},
		{"exactly 80 runes", eighty, eighty},
		{"81 runes", eighty + "c", strings.Repeat("a", 79) + "…"},
		{"cjk", cjk, strings.Repeat("中", 79) + "…"},
		{"emoji", emoji, strings.Repeat("🚀", 79) + "…"},
		{"space before the cut", strings.Repeat("a", 78) + "  bcd", strings.Repeat("a", 78) + "…"},
		{"long prompt", prompt, Cut("整理 夜间 清理 任务的 输出， 并且 总结每一个失败 🚀 then report back with the list of files that failed and why", 79) + "…"},
		{"markup and key lines", "<command-name>/review</command-name>\ncwd: /code/x\n\nReview the cache", "Review the cache"},
		{"json on one line", `{"cwd":"/code/x","id":1}` + "\nShip it", "Ship it"},
		{"json array", "[\n  {\"a\": [1, 2]},\n  \"b\"\n]\nAfter the array", "After the array"},
		{"only data", "{\n  \"a\": \"b\"\n}\n<tag>\nkey: value\n", ""},
		{"bracketed word", "[WIP] fix the parser", "[WIP] fix the parser"},
		{"capitalised label", "Fix: the login form", "Fix: the login form"},
		{"link", "https://example.com/x is down", "https://example.com/x is down"},
		{"heart", "<3 thanks for the fix", "<3 thanks for the fix"},
		{"quoted words", `"Hello" from the greeter`, `"Hello" from the greeter`},
	} {
		got := TitleLine(c.in)
		if got != c.want {
			t.Errorf("%s: TitleLine = %q, want %q", c.name, got, c.want)
		}
		if n := utf8.RuneCountInString(got); n > TitleMax {
			t.Errorf("%s: %d runes", c.name, n)
		}
	}
}

func TestListLabelFallsBackToTheDirectoryAndKeepsTheSpace(t *testing.T) {
	t.Parallel()
	if got := ListLabel(proto.Session{Title: "{\n\"a\": 1\n}", Cwd: "/code/sample"}); got != "sample" {
		t.Errorf("a title of data only: %q", got)
	}
	if got := ListLabel(proto.Session{Title: longPrompt(), Cwd: "/code/sample", SpaceName: "Team"}); !strings.HasPrefix(got, "Team › 整理") ||
		utf8.RuneCountInString(got) > TitleMax+len("Team › ") {
		t.Errorf("a long prompt in a space: %q", got)
	}
}

func TestClauseIsWhatAScopeBeginsWith(t *testing.T) {
	for words, want := range map[string]string{
		"Server only, in this checkout":                     "Server only",
		"Only src/router.py and its tests. Do not commit":   "Only src/router.py and its tests",
		"Only the worktree /home/someone/work/app":          "Only the worktree",
		"## Review the `parse` function":                    "Review the",
		"只改服务端，不动网页":                                        "只改服务端",
		"See https://example.com/a for the plan":            "See",
		"**Read-only** latency analysis (no writes)":        "Read-only latency analysis",
		"  \n\nA second line\nand a third":                  "A second line",
		"one two three four five six seven eight nine ten.": "one two three four five six seve…",
		"1. Server only":                                    "Server only",
		"2) Read the plan, then answer":                     "Read the plan",
		"任务：导出加时区":                                          "导出加时区",
		"Task: export with time zones":                      "export with time zones",
		"Port the parser to C#, keep it":                    "Port the parser to C#",
		"- Review the export":                               "Review the export",
		"— — —":                                             "",
		"":                                                  "",
		"/work/app":                                         "",
	} {
		if got := Clause(words, 32); got != want {
			t.Errorf("Clause(%q) = %q, want %q", words, got, want)
		}
	}
}
