package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// schedule_update reaches the schedule through the assistant's own catalog: a routine's timing and its own model
// change in place through the app's checks (PrepareEdit included), and the reply shows before → after.
func TestScheduleUpdateChangesARoutineInPlace(t *testing.T) {
	s, f, _ := modelService(t)
	ctx := context.Background()
	f.zshrc = map[string][]proto.Launcher{"server": {{Name: "cheap", Model: "cheap-default"}}}
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.claude", Model: "claude-opus-5-5", Effort: "high"})
	if _, err := s.runTool(ctx, "server", "main", "schedule_followup",
		json.RawMessage(`{"title":"Patrol","prompt":"Check the queue","cron":"0 9 * * *","new_conversation":true,"launcher":"cheap","model":"cheap-model","effort":"low"}`)); err != nil {
		t.Fatal(err)
	}
	var routine schedule.Task
	for _, task := range snapshotSchedule(s, ctx).tasks {
		if task.Title == "Patrol" {
			routine = task
		}
	}
	out, err := s.runTool(ctx, "server", "main", "schedule_update",
		json.RawMessage(`{"id":"`+routine.ID+`","cron":"30 8 * * 1-5","effort":"high"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Updated " + routine.ID, "→ cron `30 8 * * 1-5`", "- effort: low → high", "Next runs ("} {
		if !strings.Contains(out, want) {
			t.Errorf("reply lacks %q:\n%s", want, out)
		}
	}
	if saved, _ := s.scheduledTask(ctx, routine.ID); saved.Cron != "30 8 * * 1-5" || saved.Title != "Patrol" || saved.Prompt != "Check the queue" {
		t.Fatalf("saved %+v", saved)
	}
	if b, err := s.resolveModel(ctx, "task."+routine.ID); err != nil || b != (ModelBinding{Provider: "launcher.cheap", Model: "cheap-model", Effort: "high"}) {
		t.Fatalf("routine model: %+v %v", b, err)
	}
}

// Main loads schedule_update through persona_call; a to-do supervisor and a worker Agent, which have no schedule
// tools, cannot call it.
func TestScheduleUpdateIsMainsDeferredToolAndNoAgentsTool(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	s.SetExtensions(leanBudgetExt{})
	ctx := t.Context()
	main := s.sessionMCPTools(ctx, "server", "conv1", true, false)
	if i := slices.IndexFunc(main, func(tool proto.Tool) bool { return tool.Name == "schedule_update" }); i < 0 || !main[i].DeferLoading || main[i].CoreRank != 0 {
		t.Fatalf("main's schedule_update: listed %v, want present and deferred", i >= 0)
	}
	supervisor := startTaskLeader(t, s, f).Agents[0].SessionID
	args := json.RawMessage(`{"id":"fu_0000","title":"Renamed"}`)
	for _, session := range []string{supervisor, "worker-lazy"} {
		if slices.ContainsFunc(s.sessionMCPTools(ctx, "box", session, false, false), func(tool proto.Tool) bool { return tool.Name == "schedule_update" }) {
			t.Errorf("%s lists schedule_update", session)
		}
		if res := s.mcpCall(ctx, "box", session, "schedule_update", args, false); !res.IsError || !strings.Contains(res.Content[0].Text, "unknown tool schedule_update") {
			t.Errorf("%s called schedule_update: %+v", session, res)
		}
	}
}

func TestScheduleUpdateReportsLongPromptAndAgentTargetModelEdits(t *testing.T) {
	s, f, _ := modelService(t)
	ctx := context.Background()
	f.zshrc = map[string][]proto.Launcher{
		"server": {
			{Name: "alpha", Model: "alpha-1"},
			{Name: "beta", Model: "beta-1"},
		},
	}
	prefix := strings.Repeat("Review open PRs, check failing checks, and summarize actionable issues concisely. ", 2)
	createArgs, _ := json.Marshal(map[string]any{
		"title":  "Repo Patrol",
		"prompt": prefix + "Use checklist v1.",
		"every":  "30m",
		"agent_target": map[string]any{
			"mode":     "new_agent",
			"machine":  "server",
			"cwd":      "/repo/app",
			"launcher": "alpha",
			"model":    "alpha-1",
			"effort":   "low",
		},
	})
	if _, err := s.runTool(ctx, "server", "main", "schedule_followup", createArgs); err != nil {
		t.Fatal(err)
	}
	var task schedule.Task
	for _, item := range snapshotSchedule(s, ctx).tasks {
		if item.Title == "Repo Patrol" {
			task = item
		}
	}
	if task.ID == "" {
		t.Fatal("scheduled task not created")
	}

	// Standalone prompt edit past 80 runes persists and reports - prompt:.
	promptV2 := prefix + "Use checklist v2 with regression notes."
	args, _ := json.Marshal(map[string]any{"id": task.ID, "prompt": promptV2})
	out, err := s.runTool(ctx, "server", "main", "schedule_update", args)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "already had these settings") || !strings.Contains(out, "- prompt: ") || !strings.Contains(out, "checklist v1") || !strings.Contains(out, "checklist v2") {
		t.Fatalf("standalone long prompt update reply:\n%s", out)
	}
	if saved, _ := s.scheduledTask(ctx, task.ID); saved.Prompt != promptV2 {
		t.Fatalf("saved prompt = %q, want %q", saved.Prompt, promptV2)
	}

	// Combined title + prompt edit past 80 runes persists and reports both fields.
	promptV3 := prefix + "Use checklist v3 with release sign-off."
	args, _ = json.Marshal(map[string]any{"id": task.ID, "title": "Repo Patrol v3", "prompt": promptV3})
	out, err = s.runTool(ctx, "server", "main", "schedule_update", args)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`- title: "Repo Patrol" → "Repo Patrol v3"`, "- prompt: ", "checklist v2", "checklist v3"} {
		if !strings.Contains(out, want) {
			t.Fatalf("combined update reply lacks %q:\n%s", want, out)
		}
	}
	if saved, _ := s.scheduledTask(ctx, task.ID); saved.Title != "Repo Patrol v3" || saved.Prompt != promptV3 {
		t.Fatalf("saved %+v", saved)
	}

	// Updating new_agent launcher/model/effort persists and reports - agent_target:.
	args, _ = json.Marshal(map[string]any{
		"id": task.ID,
		"agent_target": map[string]any{
			"mode":     "new_agent",
			"machine":  "server",
			"cwd":      "/repo/app",
			"launcher": "beta",
			"model":    "beta-2",
			"effort":   "high",
		},
	})
	out, err = s.runTool(ctx, "server", "main", "schedule_update", args)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"- agent_target: ", "launcher alpha", "model alpha-1", "effort low", "launcher beta", "model beta-2", "effort high"} {
		if !strings.Contains(out, want) {
			t.Fatalf("agent_target update reply lacks %q:\n%s", want, out)
		}
	}
	if saved, _ := s.scheduledTask(ctx, task.ID); saved.AgentTarget == nil || saved.AgentTarget.Launcher != "beta" || saved.AgentTarget.Model != "beta-2" || saved.AgentTarget.Effort != "high" {
		t.Fatalf("saved agent_target = %+v", saved.AgentTarget)
	}
}
