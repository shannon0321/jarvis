package assistant

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAgentsListSearchesOlderAndArchivedHistoryAndHonorsState(t *testing.T) {
	s, f := newQuietService(t)
	now := time.Now()
	work := boxAgent("working-needle")
	work.Title, work.UpdatedAt, work.State, work.Status = "Switchboard", now.Add(-3*time.Hour), proto.StateWorking, proto.StatusWorking
	work.Work = &proto.WorkState{Phase: proto.WorkDone, Line: "cedar"}
	idle := boxAgent("idle-needle")
	idle.Title, idle.LastText, idle.UpdatedAt, idle.State, idle.Status = "Switchboard", "Cedar", now, proto.StateIdle, proto.StatusIdle
	ended := boxAgent("older-needle")
	ended.Title, ended.UpdatedAt, ended.State, ended.Status = "Switchboard", now.Add(-3*24*time.Hour), proto.StateOffline, proto.StatusOffline
	ended.SourceKind, ended.Capabilities = proto.SourceClaudeDesktop, &proto.SessionCapabilities{Read: true}
	ended.SetAliases([]string{"older-transcript"})
	archived := boxAgent("archived-needle")
	archived.Title, archived.LastText, archived.Archived = "Switchboard", "CEDAR", true
	deleted := boxAgent("deleted-needle")
	deleted.Title, deleted.LastText = "Switchboard", "CEDAR"
	deleted.SetDeleted(true)
	private := boxAgent("private-needle")
	private.Title, private.LastText, private.Space = "Switchboard", "CEDAR", "private"
	f.setSessions("box", work, idle, ended, archived, deleted, private)
	var mu sync.Mutex
	var histories []string
	f.answerNode(DeviceSessionItems, func(machine string, raw json.RawMessage) (any, error) {
		var args struct {
			ID   string `json:"session_id"`
			Lazy bool   `json:"lazy_images"`
		}
		if err := json.Unmarshal(raw, &args); err != nil || machine != "box" || !args.Lazy {
			t.Errorf("not a lightweight history read on the selected machine: %s %s (%v)", machine, raw, err)
		}
		mu.Lock()
		histories = append(histories, args.ID)
		mu.Unlock()
		return map[string]any{
			"items":   []proto.Item{{Kind: proto.KindText, Role: "user", Text: "The cedar relay needs review."}},
			"partial": args.ID == ended.SessionID,
		}, nil
	})
	list := func(args map[string]any) string {
		t.Helper()
		out, err := runJSON(t, s, "conv1", "agents_list", args)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := list(nil); strings.Contains(out, "older-needle") || len(histories) != 0 {
		t.Fatalf("no-query default expanded or read history: %q, %v", out, histories)
	}
	out := list(map[string]any{"machine": "box", "query": " CEDAR  switchBOARD "})
	working, idleAt, offline := strings.Index(out, "[working]"), strings.Index(out, "[idle]"), strings.Index(out, "[offline]")
	if working < 0 || idleAt < working || offline < working || !strings.Contains(out, "archived-needle") ||
		strings.Contains(out, "deleted-needle") || strings.Contains(out, "private-needle") || strings.Contains(out, "relay needs review") ||
		!strings.Contains(out, "Recent history search was incomplete.") {
		t.Fatalf("search result: %s", out)
	}
	if len(histories) != 1 || histories[0] != ended.SessionID {
		t.Fatalf("only the unmatched eligible row should read history: %v", histories)
	}
	if out := list(map[string]any{"state": "active", "query": "cedar switchboard"}); !strings.Contains(out, work.SessionID) ||
		strings.Contains(out, idle.SessionID) || strings.Contains(out, ended.SessionID) {
		t.Fatalf("explicit active: %s", out)
	}
	if out := list(map[string]any{"state": "archived", "query": "cedar switchboard"}); !strings.Contains(out, archived.SessionID) || strings.Contains(out, ended.SessionID) {
		t.Fatalf("explicit archived: %s", out)
	}
	for _, id := range []string{ended.SessionID, "older-transcript"} {
		out, err := runJSON(t, s, "conv1", "agent_read", map[string]any{"session_id": id})
		if err != nil || !strings.Contains(out, "cedar relay") || histories[len(histories)-1] != id {
			t.Fatalf("read %s: %s (%v), calls %v", id, out, err, histories)
		}
	}
}

// agents_list finds an Agent by the id or the title of the to-do it works on, though its own row says neither.
func TestAgentsListSearchFindsAnAgentByItsToDo(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	worker, other := boxAgent("todo-worker"), boxAgent("todo-bystander")
	worker.Title, other.Title = "Session alpha", "Session beta"
	worker.State, worker.Status, other.State, other.Status = proto.StateWorking, proto.StatusWorking, proto.StateWorking, proto.StatusWorking
	f.setSessions("box", worker, other)
	todo, err := s.createTaskTodo(t.Context(), "修复登录崩溃", "notes", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(t.Context(), todo.ID, "box", worker.SessionID, worker.Title, "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{todo.ID, "登录崩溃"} {
		out, err := runJSON(t, s, "conv1", "agents_list", map[string]any{"query": query})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, worker.SessionID) || strings.Contains(out, other.SessionID) {
			t.Fatalf("%q: %s", query, out)
		}
	}
}
