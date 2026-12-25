package assistant

import (
	"context"
	"testing"
	"unicode/utf8"
)

// What a task's prompt opens with for the agent is not its todo's title (#2775).
func TestCleanTodoTitle(t *testing.T) {
	for in, want := range map[string]string{
		"ultrathink ultracode 主人 11-05 19:47 的反馈，已授权直接开工：待办标题改成短标题": "待办标题改成短标题",
		"秘书派活（主人授权过，直接做）：查 CI 为什么挂了":                                "查 CI 为什么挂了",
		"think hard 修登录崩溃":       "修登录崩溃",
		"【派活】11/05 08:30 的消息：周报": "周报",
		"看看 CI 为什么挂了":            "看看 CI 为什么挂了",
		"修复 3.2 的崩溃":             "修复 3.2 的崩溃", // a version number is not a date
		"v2.0 发布说明":              "v2.0 发布说明",
		"11-05 的反馈：周报":           "周报",
		"ultrathink":             "",
		"把收件箱的分拣改成按会话合并，再给每件事写一句总结，最后跑一遍回放":                     "把收件箱的分拣改成按会话合并，再给每件事",
		"ultrathink ultracode 主人 11-05 19:47 反馈，直接做：把待办标题改成短标题": "把待办标题改成短标题",
		"一二三四五六七八九十一二三四五👨‍👩‍👧‍👦 家庭相册":                           "一二三四五六七八九十一二三四五",
		"🚀 把首页加载速度提上来": "🚀 把首页加载速度提上来",
		// # * > and a backtick mid-line are text, not noise (#3869).
		"修复 C# 编译错误":               "修复 C# 编译错误",
		"A* 寻路":                    "A* 寻路",
		"跟进 #3471 的回归":             "跟进 #3471 的回归",
		"检查 a>b 的边界":               "检查 a>b 的边界",
		"### 修复 C# 编译错误":           "修复 C# 编译错误",
		"- 跟进 #3471":               "跟进 #3471",
		"+ 列表待办":                   "列表待办",
		"`code` 路径也要保留":            "code 路径也要保留",
		"**加粗**的待办":                "加粗的待办",
		"**只有开头两个星号":               "**只有开头两个星号", // a lone marker is not a wrap
		`<at id="u1">某人</at> 跟进回归`: "跟进回归",
	} {
		if got := cleanTodoTitle(in, maxTodoTitle); got != want {
			t.Errorf("cleanTodoTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// The assistant's own title stays when it is a real one, however long; one that opens like a prompt is cleaned by
// deterministic rules with zero model calls.
func TestTaskTitle(t *testing.T) {
	s := newTestService(t, newFakeHub())
	ctx := context.Background()
	long := "ultrathink 主人 11-05 19:47 的反馈，已授权直接开工：修登录崩溃，顺便把日志也整理一下再发版"
	for _, c := range []struct {
		given, prompt, want string
	}{
		{"修登录崩溃", long, "修登录崩溃"},
		{"", long, "修登录崩溃，顺便把日志也整理一下再发版"},
		{"ultrathink 修登录崩溃", long, "修登录崩溃"},
		{long, long, "修登录崩溃，顺便把日志也整理一下再发版"},
	} {
		got := s.taskTitle(ctx, c.given, c.prompt)
		if got != c.want {
			t.Errorf("taskTitle(%q) = %q, want %q", c.given, got, c.want)
		}
		if n := utf8.RuneCountInString(got); n > maxTodoTitle {
			t.Errorf("%q has %d characters", got, n)
		}
	}
	real := "修登录崩溃并把相关的日志整理成一份清楚的报告，然后再发一个修好的版本给主人看看"
	if got := s.taskTitle(ctx, real, long); got != real {
		t.Errorf("a long real title became %q", got)
	}
}

// task_plan's todo: a prompt-like title from the assistant is cleaned deterministically.
func TestPlanTaskTodoTitle(t *testing.T) {
	s := newTestService(t, newFakeHub())
	ctx := context.Background()
	got := s.taskTitle(ctx, "秘书派活（主人授权过）：把周报发到群里", "秘书派活（主人授权过）：把周报发到群里，先给我看一眼")
	if got != "把周报发到群里" {
		t.Fatalf("%q", got)
	}
}
