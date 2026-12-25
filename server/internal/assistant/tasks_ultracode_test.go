package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// task_plan has no ultracode field so direct tool dispatches omit it; stored plans carrying Ultracode pass it through when true.
func TestTaskPlanUltracode(t *testing.T) {
	for _, c := range []struct {
		name      string
		ultracode *bool
		want      bool
	}{
		{"tool task_plan omits ultracode", nil, false},
		{"stored plan with ultracode on", func() *bool { b := true; return &b }(), true},
		{"stored plan with ultracode off", func() *bool { b := false; return &b }(), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := newTaskService(t)
			ctx := context.Background()
			if c.ultracode == nil {
				task := map[string]any{"title": "重构同步层", "prompt": "把同步层拆成三个模块并补测试", "machine": "box", "cwd": "/code/app"}
				args, _ := json.Marshal(map[string]any{"tasks": []any{task}})
				if _, err := s.toolTaskPlan(ctx, "conv1", args); err != nil {
					t.Fatalf("plan: %v", err)
				}
			} else {
				id := saveStoredPlan(t, s, "conv1", PlanTask{Title: "重构同步层", Prompt: "把同步层拆成三个模块并补测试",
					Machine: "box", Cwd: "/code/app", Ultracode: c.ultracode})
				if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, "the agent to start", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == 1 })
			f.mu.Lock()
			start := f.starts[0]
			f.mu.Unlock()
			if v, sent := start["ultracode"]; sent != c.want || sent && v != true {
				t.Fatalf("session.start ultracode = %v (sent %v), want %v", v, sent, c.want)
			}
		})
	}
}

// A start refused for its ultracode (a Codex launcher, an old Claude Code, a node too old for it) goes again without
// it: the task starts, its card and receipt say why, and the stored plan stops asking for it (#3596).
func TestTaskStartsWithoutUltracodeWhenRefused(t *testing.T) {
	for _, refusal := range []*rpc.Error{
		{Code: "ultracode_unsupported", Message: "只有 Claude Code Agent 支持 ultracode"},
		{Code: proto.CodeNodeOutdated, Message: "这台机器上的 personad 太旧，还不支持 ultracode，需要更新 node"},
	} {
		t.Run(refusal.Code, func(t *testing.T) {
			s, f := newTaskService(t)
			f.refuseUltra = refusal
			ctx := context.Background()
			on := true
			planID := saveStoredPlan(t, s, "conv1", PlanTask{Title: "重构同步层", Prompt: "把同步层拆成三个模块并补测试",
				Machine: "box", Cwd: "/code/app", Ultracode: &on})
			if _, err := dispatchStoredPlan(ctx, s, planID); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the start without ultracode", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.agents == 1 })
			f.mu.Lock()
			starts := append([]map[string]any(nil), f.starts...)
			f.mu.Unlock()
			if len(starts) != 2 || starts[0]["ultracode"] != true {
				t.Fatalf("starts %v: want the refused one with ultracode, then one without", starts)
			}
			if _, sent := starts[1]["ultracode"]; sent {
				t.Fatalf("the second start asked for ultracode again: %v", starts[1])
			}
			var stored *TaskPlan
			waitFor(t, "the plan to record the start", func() bool {
				p, err := s.loadPlan(ctx, planID)
				if err != nil || p == nil {
					return false
				}
				stored = p
				pt := p.Tasks[0]
				return pt.Ultracode != nil && !*pt.Ultracode && strings.Contains(pt.Why, refusal.Message)
			})
			if pt := stored.Tasks[0]; pt.Error != "" {
				t.Fatalf("the task reads as not started: %q", pt.Error)
			}
		})
	}
}

// Only a refusal of ultracode, of a start that asked for it, starts again without it.
func TestUltracodeRefusal(t *testing.T) {
	asked := map[string]any{"ultracode": true}
	for _, c := range []struct {
		name   string
		err    error
		params map[string]any
		want   bool
	}{
		{"unsupported", &rpc.Error{Code: "ultracode_unsupported", Message: "x"}, asked, true},
		{"old node", &rpc.Error{Code: proto.CodeNodeOutdated, Message: "x"}, asked, true},
		{"not asked", &rpc.Error{Code: "ultracode_unsupported", Message: "x"}, map[string]any{}, false},
		{"another refusal", &rpc.Error{Code: "codex_needs_prompt", Message: "x"}, asked, false},
		{"not a refusal", errors.New("connection reset"), asked, false},
		{"no error", nil, asked, false},
	} {
		s, _ := newTaskService(t)
		if _, got := s.ultracodeRefusal(context.Background(), c.err, c.params); got != c.want {
			t.Errorf("%s: refused %v, want %v", c.name, got, c.want)
		}
	}
}

// A start refused for ultracode whose second try fails as well leaves the task asking for it: moved to a computer that
// can, it gets it (#3596).
func TestTaskKeepsUltracodeWhenTheStartWithoutItFails(t *testing.T) {
	s, f := newTaskService(t)
	f.refuseUltra = &rpc.Error{Code: "ultracode_unsupported", Message: "请升级到 Claude Code 2.1.284 或更新版本"}
	f.startFailed = "zsh: command not found: claude" // the start without it went out, and its launcher failed
	on := true
	task := PlanTask{Title: "重构同步层", Prompt: "把同步层拆成三个模块", Machine: "box", Cwd: "/code/app", Ultracode: &on}
	if _, _, err := s.startTaskAgent(context.Background(), &task, false); err == nil {
		t.Fatal("the failed start went through")
	}
	if task.Ultracode == nil || !*task.Ultracode || strings.Contains(task.Why, "ultracode") {
		t.Fatalf("a start that did not happen turned ultracode off (%v, why %q)", task.Ultracode, task.Why)
	}
}
