package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSessionCatalogDeliversSkillToOwningAppServer(t *testing.T) {
	f := newStoreFixture(t, Config{})
	cwd := t.TempDir()
	file := filepath.Join(cwd, "SKILL.md")
	if err := os.WriteFile(file, []byte("review"), 0600); err != nil {
		t.Fatal(err)
	}
	started := f.call("session.start", map[string]string{"cwd": cwd})
	proc := f.spawned()
	app := proc.app
	app.answer(app.receive("thread/start"), map[string]any{"thread": map[string]string{"id": "thread-main", "cwd": cwd}})
	row := <-started
	var catalog proto.RuntimeCatalog
	done := make(chan error, 1)
	go func() {
		done <- f.node.Call(f.ctx, proto.MethodSessionCatalog, map[string]string{"session_id": row.SessionID}, &catalog)
	}()
	req := app.receive("skills/list")
	var query struct {
		Cwds        []string
		ForceReload bool
	}
	if json.Unmarshal(req.Params, &query) != nil || len(query.Cwds) != 1 || query.Cwds[0] != cwd || !query.ForceReload {
		t.Fatalf("query %s", req.Params)
	}
	app.answer(req, map[string]any{"data": []any{map[string]any{"cwd": cwd, "skills": []any{
		map[string]any{"name": "design", "path": file, "enabled": true},
		map[string]any{"name": "disabled", "path": file, "enabled": false},
	}}}})
	if err := <-done; err != nil || !catalog.Complete || len(catalog.Skills) != 1 {
		t.Fatalf("inventory %+v: %v", catalog, err)
	}
	for i, method := range []string{"turn/start", "turn/steer"} {
		send := f.call("session.send", map[string]any{"session_id": row.SessionID, "text": "review", "selected_skills": catalog.Skills})
		turn := app.receive(method)
		var p struct {
			Input []struct{ Type, Name, Path, Text string }
		}
		if json.Unmarshal(turn.Params, &p) != nil || len(p.Input) != 2 || p.Input[0].Name != "design" || p.Input[0].Type != "skill" || p.Input[0].Path != catalog.Skills[0].Path || p.Input[1].Text != "review" {
			t.Fatalf("%s: %s", method, turn.Params)
		}
		if i == 0 {
			app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "t"}})
			app.answer(turn, map[string]any{"turn": map[string]string{"id": "t"}})
		} else {
			app.answer(turn, map[string]string{"turnId": "t"})
		}
		<-send
	}
}
