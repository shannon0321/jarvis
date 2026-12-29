package node

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestOrdinarySkillsNeverReachUnsupportedRuntime(t *testing.T) {
	n, _ := runtimeNode(t)
	runtime := dialRuntime(t, n, dshHello())
	_ = runtime.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-skills", "status": "idle"}}})
	waitFor(t, "runtime listed", func() bool { _, ok := listed(t, n)["session-skills"]; return ok })
	text := `<persona-context kind="skill" ref="old-selection">review</persona-context>` + "\nReview"
	if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": "session-skills", "text": text, "skill_owner": "agents:helper"}); err == nil {
		t.Fatal("unsupported runtime accepted a selection")
	}
	if len(runtime.got("session.send")) != 0 {
		t.Fatal("a skill reference reached the unsupported runtime")
	}
	if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": "session-skills", "text": "Literal @review"}); err != nil {
		t.Fatal(err)
	}
	if len(runtime.got("session.send")) != 1 {
		t.Fatal("plain chat stopped working")
	}
}

func TestOrdinaryCodexSkillsUseOwningConnection(t *testing.T) {
	n := remoteTestNode(t)
	// The catalog reports resolved paths; on macOS t.TempDir() is under a symlink.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f, c := connectRemoteFixture(t, n, home, "one", remoteRaw)
	id := n.registerCodex(home, remoteRaw, "")
	file := filepath.Join(home, ".agents", "skills", "review", "SKILL.md")
	writeFile(t, file, "---\nname: review\n---\nInstructions\n")
	f.mu.Lock()
	f.response = func(method string, params map[string]any) (any, bool) {
		if method != "skills/list" {
			return nil, false
		}
		return map[string]any{"data": []any{map[string]any{"cwd": home, "skills": []any{
			map[string]any{"name": "review", "path": file, "scope": "repo", "enabled": true},
		}, "errors": []any{}}}}, true
	}
	f.mu.Unlock()
	owner := "agents:helper"
	catalog, err := n.sessionSkillCatalog(context.Background(), owner, id)
	if err != nil || !catalog.Complete || len(catalog.Skills) != 1 {
		t.Fatalf("catalog: %+v %v", catalog, err)
	}
	if f.count("thread/resume") != 0 || f.count("turn/start") != 0 {
		t.Fatal("catalog took over the thread")
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">review</persona-context>` + "\nReview"
	for _, method := range []string{"turn/start", "turn/steer"} {
		if err := n.send(withSkillOwner(context.Background(), owner), id, text, nil, sendOpts{}); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		for _, m := range f.got {
			if m.Method != method {
				continue
			}
			var p struct{ Input []map[string]any }
			_ = json.Unmarshal(m.Params, &p)
			if len(p.Input) < 2 || p.Input[0]["type"] != "skill" || p.Input[0]["path"] != file || p.Input[0]["name"] != "review" {
				t.Errorf("%s lost typed selection: %s", method, m.Params)
			}
		}
		f.mu.Unlock()
		if f.count(method) != 1 {
			t.Fatalf("missing %s", method)
		}
	}
	before := f.count("turn/steer")
	if err := n.send(withSkillOwner(context.Background(), "agents:other"), id, text, nil, sendOpts{}); err == nil {
		t.Fatal("foreign manager ref sent")
	}
	c.close()
	_, _ = connectRemoteFixture(t, n, home, "replacement", remoteRaw)
	if err := n.send(withSkillOwner(context.Background(), owner), id, text, nil, sendOpts{}); err == nil {
		t.Fatal("old connection ref sent")
	}
	if f.count("turn/steer") != before {
		t.Fatal("invalid selection was delivered")
	}
	if err := n.send(context.Background(), id, "Literal @review", nil, sendOpts{}); err != nil {
		t.Fatal(err)
	}
}

// TestRuntimeSkillCatalogRoundTrip exercises the manager-facing RPC and the
// driver's send contract. No client path participates in the selection.
func TestRuntimeSkillCatalogRoundTrip(t *testing.T) {
	n, _ := runtimeNode(t)
	cwd := t.TempDir()
	hello := map[string]any{"runtime": "codex", "name": "App", "agent": "codex", "launcher": "codex", "caps": map[string]any{"start": true, "send": true, "session_catalog": true}}
	driver := dialRuntime(t, n, hello)
	const id = "session-bound-skill"
	file := filepath.Join(cwd, ".agents", "skills", "design", "SKILL.md")
	writeFile(t, file, "---\nname: design\n---\nReview")
	driver.mu.Lock()
	driver.answer = func(method string, _ json.RawMessage) (any, error) {
		if method == "session.catalog" {
			return map[string]any{"complete": true, "skills": []map[string]string{{"name": "design", "path": file, "source": "repo"}}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	driver.mu.Unlock()
	publish := func(launcher string) {
		row := map[string]any{"session_id": id, "status": "idle", "cwd": cwd, "agent": "codex", "launcher": launcher}
		if err := driver.peer.Notify("runtime.sessions", map[string]any{"sessions": []any{row}}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "catalog row", func() bool { return listed(t, n)[id].Launcher == launcher })
	}
	publish("codex")
	row := listed(t, n)[id]
	if row.Capabilities == nil || row.Capabilities.Harness == nil || !row.Capabilities.Harness.SessionCatalog {
		t.Fatalf("missing capability: %+v", row)
	}
	const owner = "agents:fixture"
	raw, err := nodeCall(t, n, "session.skills", map[string]any{"session_id": id, "skill_owner": owner})
	var catalog assistantskills.Catalog
	if err != nil || json.Unmarshal(raw, &catalog) != nil || len(catalog.Skills) != 1 || len(catalog.Commands) != 1 || catalog.Commands[0].Name != "/compact" || strings.Contains(string(raw), file) {
		t.Fatalf("catalog %s %v", raw, err)
	}
	text := `<persona-context kind="skill" ref="` + catalog.Skills[0].ID + `">design</persona-context>` + "\n\nCheck"
	send := func(message string) error {
		_, err := nodeCall(t, n, "session.send", map[string]any{"session_id": id, "text": text, "skill_owner": owner, "client_msg_id": message})
		return err
	}
	if err := send("first"); err != nil {
		t.Fatal(err)
	}
	got := driver.got("session.send")
	var in struct {
		Skills []struct{ Name, Path string } `json:"selected_skills"`
	}
	if len(got) != 1 || json.Unmarshal(got[0], &in) != nil || len(in.Skills) != 1 || in.Skills[0].Path != file {
		t.Fatalf("selection lost %s", got)
	}
	publish("other")
	if err := send("second"); err == nil || len(driver.got("session.send")) != 1 {
		t.Fatalf("stale selection reached a different launcher: %v", err)
	}
}

func TestLegacyRuntimeSkillCatalogKeepsTextCommands(t *testing.T) {
	n, _ := runtimeNode(t)
	h := dialRuntime(t, n, map[string]any{"runtime": "codex", "agent": "codex", "launcher": "codex", "name": "App", "caps": map[string]any{"send": true}})
	const id = "session-legacy-catalog"
	_ = h.peer.Notify("runtime.sessions", map[string]any{"sessions": []any{map[string]any{"session_id": id, "launcher": "codex", "cwd": t.TempDir(), "status": "idle"}}})
	waitFor(t, "legacy runtime", func() bool { return listed(t, n)[id].Launcher == "codex" })
	out, err := n.listSlashCommands(t.Context(), proto.SlashCommandQuery{SessionID: id})
	if err != nil || len(out.Commands) != 1 || out.Commands[0].Name != "/compact" || len(h.got("session.catalog")) != 0 {
		t.Fatalf("legacy catalog: %+v %v", out, err)
	}
}
