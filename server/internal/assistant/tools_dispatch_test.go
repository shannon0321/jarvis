package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// A tool that stands for several operations runs the one its arguments name, and a shape that could mean two of them
// is refused rather than guessed.
func TestToolShapesAreRefused(t *testing.T) {
	s := &Service{}
	ctx := context.Background()
	for _, tt := range []struct {
		tool, args, err string
	}{
		{"agent_archive", `{"session_id":"s","restore":true,"force":true}`, "force does not go with it"},
		{"agent_archive", `{"session_id":"s","restore":true,"close":true}`, "close does not go with it"},
		{"todo_update", `{"id":"t1","state":"done","title":"x"}`, "a state change goes alone"},
		{"todo_update", `{"id":"t1","state":"open","report":"r"}`, "report goes with state done"},
		{"todo_update", `{"id":"t1","report":"r"}`, "report goes with state done"},
		{"todo_update", `{"id":"t1","state":"archived"}`, "state must be done, open or deleted"},
		{"agents_list", `{"kind":"conversations","machine":"m"}`, "machine is for the Agents"},
		{"agents_list", `{"kind":"agents","include_archived":true}`, "include_archived is for kind conversations"},
		{"agents_list", `{"kind":"chats"}`, "kind must be agents or conversations"},
		{"agent_read", `{"conversation":"c1","session_id":"s"}`, "conversation goes without session_id"},
	} {
		run := s.runTool
		if tt.tool == "todo_update" { // runTool loads the to-dos from the store first
			run = func(ctx context.Context, machine, self, _ string, args json.RawMessage) (string, error) {
				return s.toolTodoUpdate(ctx, machine, self, args)
			}
		}
		_, err := run(ctx, "m", "self", tt.tool, json.RawMessage(tt.args))
		if err == nil || !strings.Contains(err.Error(), tt.err) {
			t.Errorf("%s %s: error %v, want %q", tt.tool, tt.args, err, tt.err)
		}
	}
}

// No tool that was merged into another or retired answers under its own name any more, and none is listed.
func TestRetiredToolNamesAreGone(t *testing.T) {
	s := &Service{}
	ctx := context.Background()
	for _, name := range []string{"view", "skill", "model_profiles", "repositories", "todo_links", "decisions_query", "decision_record",
		"view_show", "skill_save", "model_profiles_list", "repository_add", "todo_repositories_get", "todo_repository_links_add",
		"task_start_screen", "task_start_keys", "task_retry", "task_start_repair", "agents_switch", "agent_unarchive", "todo_complete", "todo_reopen",
		"todo_delete", "concern_report", "conversations_list", "conversation_read", "agent_autoname", "agent_autoname_receipt", "todo_workspace"} {
		if s.isOwnTool(ctx, name) {
			t.Errorf("%s still routes", name)
		}
		if _, err := s.runTool(ctx, "m", "self", name, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("%s answered: %v", name, err)
		}
	}
}

// Through the conversation's entry point: todo_update with a state runs the state change directly without a card.
func TestTodoUpdateStateRunsTheStateChange(t *testing.T) {
	e := newTodoEnv(t, nil)
	putTodo(e.s, Todo{ID: "todo_memo", Title: "Memo", Origin: "conv1"})
	res, err := e.tool("todo_update", map[string]any{"id": "todo_memo", "state": "done"})
	if err != nil || !strings.HasPrefix(res, "Completed: ") {
		t.Fatalf("todo_update state done: %s %v", res, err)
	}
	if len(e.s.pendingQuestions()) != 0 {
		t.Fatal("todo_update state done showed a card")
	}
	if got := todoNow(e.s, "todo_memo"); got.DoneAt == nil {
		t.Fatal("not done")
	}
	if _, err := e.tool("todo_update", map[string]any{"id": "todo_memo", "state": "done", "title": "x"}); err == nil {
		t.Fatal("a state change with other fields ran")
	}
}
