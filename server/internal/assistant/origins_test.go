package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// originOf is a conversation's origin and ref in the last snapshot the hub got.
func originOf(f *fakeHub, id string) (string, string) {
	for _, v := range f.lastSnapshot().Sessions {
		if v.SessionID == id {
			return v.Origin, v.OriginRef
		}
	}
	return "", ""
}

// A plugin's request opens an extension's conversation; on lark.agent's model it is a Feishu /agent. An app's
// request is the user's whatever header it sends.
func TestOriginOfARequest(t *testing.T) {
	f := newFakeHub().withMachine()
	f.settings = &Settings{MachineID: "server"}
	s := newTestService(t, f)
	post := func(role, ext, purpose string) string {
		t.Helper()
		body := `{"prompt":"看看这个群在聊什么"`
		if purpose != "" {
			body += `,"purpose":"` + purpose + `"`
		}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/conversations", strings.NewReader(body+"}"))
		if role != "" {
			r.Header.Set(RoleHeader, role)
		}
		if ext != "" {
			r.Header.Set(ExtensionHeader, ext)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var out struct {
			Session proto.Session `json:"session"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out.Session.SessionID
	}
	for _, c := range []struct{ role, ext, purpose, origin, ref string }{
		{"", "", "", OriginUser, ""},
		{"full", "larkext", "", OriginUser, ""},
		{"extension", "larkext", "lark.agent", OriginLarkAgent, "larkext"},
		{"extension", "github", "", OriginExtension, "github"},
	} {
		id := post(c.role, c.ext, c.purpose)
		if o, ref := originOf(f, id); o != c.origin || ref != c.ref {
			t.Errorf("%+v: %q %q", c, o, ref)
		}
	}
}

func TestGuessOrigin(t *testing.T) {
	relay := prompts.RenderRelay(prompts.Relay{FromID: "abcd-1234", FromTitle: "1105 | 研究 | 竞品", Tool: "conversation_new", Hop: 1, MaxHops: 3, Text: "去查"})
	ev := originEvidence{tasks: map[string]string{"run": "morning"}}
	for _, c := range []struct {
		id, title, by, origin, ref string
	}{
		{"run", "随便什么", "", OriginTask, "morning"},
		{"x", "1101 | 定时 | 早报", titleByTask, OriginTask, ""},
		{"x", "1101 | 收件箱 | 张三", titleByInbox, OriginInbox, ""},
		{"x", "这是收件箱里的一件事，你作为我的 AI 分身先处理它…", "", OriginInbox, ""},
		{"x", "⏰ 早报（定时任务）", "", OriginTask, ""},
		{"x", relay, titleAuto, OriginSpawned, "abcd-1234"},
		{"x", `<persona-context kind="instructions" title="给 Agent 的说明">` + "\n我在飞书「群」里用 /agent 叫你。", titleAuto, OriginLarkAgent, ""},
		{"x", "帮我看看明天的会", titleAuto, OriginUser, ""},
		{"x", "", "", OriginUser, ""},
	} {
		if o, ref := guessOrigin(c.id, c.title, c.by, ev); o != c.origin || ref != c.ref {
			t.Errorf("guessOrigin(%q, %q, %q) = %q %q", c.id, c.title, c.by, o, ref)
		}
	}
}

// The backfill fills what has no origin yet from what the hub still knows, never touches one the start noted, and
// can run again: nothing changes the second time, and a redo never takes one back to the user's.
func TestBackfillOrigins(t *testing.T) {
	ctx := context.Background()
	h := readyInboxHub(t)
	f := h.f
	setSettings(t, h.Service, func(v *Settings) { v.MachineID, v.Main = "server", "main" })
	dir := "/home/me/.persona/assistant"
	it := actionItem("mail:1", time.Now())
	it.Title = "李四的周报"
	putItems(t, h.Service, it)
	setTasks(h.Service, schedule.Task{ID: "r", Title: "早报", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, RunSessionID: "old-task"})

	started, err := h.Start(ctx, StartParams{Text: "x", Origin: OriginExtension, OriginRef: "github"})
	if err != nil {
		t.Fatal(err)
	}
	relay := prompts.RenderRelay(prompts.Relay{FromID: "main", FromTitle: "主对话", Tool: "conversation_new", Hop: 1, MaxHops: 3, Text: "去查"})
	h.titleNew("server", "old-spawned", time.Now())
	f.setItems(proto.Item{Role: "user", Kind: proto.KindText, Text: relay})
	list := []proto.Session{
		{SessionID: "main", Cwd: dir, Title: "早"},
		{SessionID: "old-inbox", Cwd: dir, Title: "这是收件箱里的一件事，你作为我的 AI 分身先处理它…"},
		{SessionID: "old-inbox2", Cwd: dir, Title: "这是收件箱里的一件事，你作为我的 AI 分身先处理它…"},
		{SessionID: "old-task", Cwd: dir, Title: "⏰ 早报"},
		{SessionID: "old-spawned", Cwd: dir, Title: "去查"},
		{SessionID: "old-user", Cwd: dir, Title: "帮我写周报"},
		{SessionID: started.SessionID, Cwd: dir, Title: "x"},
		{SessionID: "agent", Cwd: "/home/me/code/app", PaneID: "w1:p1", Title: "这是收件箱里的一件事"}, // not an assistant conversation
	}
	res, err := h.backfillOrigins(ctx, "server", list, false)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{
		"main": {OriginUser, ""}, "old-inbox": {OriginInbox, ""}, "old-inbox2": {OriginInbox, ""}, "old-task": {OriginTask, "r"},
		"old-spawned": {OriginSpawned, "main"}, "old-user": {OriginUser, ""}, started.SessionID: {OriginExtension, "github"},
	}
	for id, w := range want {
		if o, ref := originOf(f, id); o != w[0] || ref != w[1] {
			t.Errorf("%s: %q %q, want %v", id, o, ref, w)
		}
	}
	if o, _ := originOf(f, "agent"); o != "" {
		t.Errorf("an agent got an origin: %q", o)
	}
	if res.Checked != 6 || res.Filled[OriginInbox] != 2 || res.Filled[OriginUser] != 2 {
		t.Errorf("result %+v", res)
	}

	again, err := h.backfillOrigins(ctx, "server", list, false)
	if err != nil || again.Checked != 0 || len(again.Filled) != 0 {
		t.Fatalf("a second run: %+v %v", again, err)
	}
	// A redo over the hub's decorated list (titles over the first messages, the item forgotten) keeps what it found.
	if _, err := h.InboxForget(ctx, it.Source); err != nil {
		t.Fatal(err)
	}
	f.setItems()
	decorated := []proto.Session{{SessionID: "old-spawned", Cwd: dir, Assistant: true, Title: "1105 | 研究 | 竞品"},
		{SessionID: "old-inbox", Cwd: dir, Assistant: true, Title: "1105 | 收件箱 | 李四的周报"}}
	if _, err := h.backfillOrigins(ctx, "server", decorated, true); err != nil {
		t.Fatal(err)
	}
	if o, _ := originOf(f, "old-spawned"); o != OriginSpawned {
		t.Errorf("redo took it back: %q", o)
	}
	if o, _ := originOf(f, "old-inbox"); o != OriginInbox {
		t.Errorf("redo: %q", o)
	}
}

// The lists the manager decorates for the apps carry the origin of the assistant's conversations (fleet_sessions.go),
// and a new origin is a change of the machine's list.
func TestFleetListsOrigins(t *testing.T) {
	ft := newFleetTestNoStore(t)
	s := ft.s
	ft.d.add("server", "服务器")
	ft.d.setSessions("server", []proto.Session{
		{SessionID: "conv-0001", Cwd: "/home/me/.persona/assistant", Title: "这是收件箱里的一件事", Status: proto.StatusDone},
		{SessionID: "agent-0001", Cwd: "/home/me/code/app", PaneID: "w1:p1", Title: "修登录", Status: proto.StatusDone},
	})
	view := SessionView{MachineID: "server", SessionID: "conv-0001", Origin: OriginInbox, OriginRef: "mail:1"}
	s.fleetTakeSnapshot(Snapshot{Sessions: []SessionView{view}})
	if c := listed(t, s, "server", "conv-0001"); c.Origin != OriginInbox || c.OriginRef != "mail:1" {
		t.Fatalf("the conversation: %q %q", c.Origin, c.OriginRef)
	}
	if c := listed(t, s, "server", "agent-0001"); c.Origin != "" {
		t.Fatalf("an agent has no origin: %q", c.Origin)
	}
	old := map[string]SessionView{"conv-0001": {MachineID: "server", SessionID: "conv-0001"}}
	if got := changedMachines(old, map[string]SessionView{"conv-0001": view}); len(got) != 1 || got[0] != "server" {
		t.Fatalf("changed: %v", got)
	}
}

// On Postgres (the test database): the backfill's origins are saved, read back by an assistant started afresh (a
// restart), and running it again there changes nothing.
func TestBackfillOriginsOnPostgres(t *testing.T) {
	store := scheduleStore(t)
	ctx := context.Background()
	if err := store.PutSetting(ctx, originsKey, nil); err != nil {
		t.Fatal(err)
	}
	dir := "/home/me/.persona/assistant"
	list := []proto.Session{
		{SessionID: "pg-inbox", Cwd: dir, Title: "这是收件箱里的一件事，你作为我的 AI 分身先处理它…"},
		{SessionID: "pg-task", Cwd: dir, Title: "⏰ 早报（定时任务）"},
		{SessionID: "pg-user", Cwd: dir, Title: "帮我写周报"},
	}
	f := newFakeHub().withMachine()
	f.settings = &Settings{MachineID: "server"}
	s := newServiceOn(t, f, store)
	res, err := s.backfillOrigins(ctx, "server", list, false)
	if err != nil || res.Checked != 3 || res.Filled[OriginInbox] != 1 || res.Filled[OriginTask] != 1 || res.Filled[OriginUser] != 1 {
		t.Fatalf("first run: %+v %v", res, err)
	}

	var saved map[string]*convOrigin
	if _, err := store.Setting(ctx, originsKey, &saved); err != nil || saved["pg-inbox"] == nil || saved["pg-inbox"].Origin != OriginInbox || saved["pg-inbox"].By != originByBackfill {
		t.Fatalf("saved: %+v %v", saved, err)
	}

	f2 := newFakeHub().withMachine()
	f2.settings = &Settings{MachineID: "server"}
	again := newServiceOn(t, f2, store)
	res, err = again.backfillOrigins(ctx, "server", list, false)
	if err != nil || res.Checked != 0 || len(res.Filled) != 0 {
		t.Fatalf("after a restart: %+v %v", res, err)
	}
	res, err = again.backfillOrigins(ctx, "server", list, true) // a redo finds the same
	if err != nil || len(res.Filled) != 0 {
		t.Fatalf("a redo: %+v %v", res, err)
	}
	again.publish(ctx)
	if o, _ := originOf(f2, "pg-task"); o != OriginTask {
		t.Fatalf("read back: %q", o)
	}
}

// The hub's snapshot says which extension's token opened a conversation, noted when it opened and from the hub's
// headers only: none for the main conversation an extension opens, one the owner makes main later (for good, also
// once main moves on), a conversation the hub's features or a channel start (whatever their origin's ref), a bus
// caller naming one, a request whose role is not an extension's, or a conversation noted before opened_by was (it is
// never backfilled).
func TestOpenedByIsTheExtensionThatAsked(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	f.settings = &Settings{MachineID: "server"}
	s := newTestService(t, f)
	openedBy := func(id string) string {
		t.Helper()
		for _, v := range f.lastSnapshot().Sessions {
			if v.SessionID == id {
				return v.OpenedBy
			}
		}
		t.Fatalf("%s is not in the snapshot", id)
		return ""
	}
	open := func(role, body string) proto.Session {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/conversations", strings.NewReader(body))
		r.Header.Set(RoleHeader, role)
		r.Header.Set(ExtensionHeader, "example-notes")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var out struct {
			Session proto.Session `json:"session"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return out.Session
	}
	c := open("extension", `{"prompt":"x"}`)
	if got := openedBy(c.SessionID); got != "example-notes" || c.OpenedBy != "example-notes" {
		t.Fatalf("an extension's request: %q, answered %q", got, c.OpenedBy)
	}
	if c := open("full", `{"prompt":"x"}`); openedBy(c.SessionID) != "" || c.OpenedBy != "" {
		t.Fatalf("an app's request naming an extension: %+v", c)
	}
	if c := open("extension", `{"prompt":"x","main":true}`); openedBy(c.SessionID) != "" || c.OpenedBy != "" {
		t.Fatalf("the main conversation: %+v", c)
	}
	put := func(body string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(body))
		r.Header.Set(RoleHeader, "full")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("PUT %s: %d %s", body, w.Code, w.Body)
		}
	}
	adopted := open("extension", `{"prompt":"x"}`)
	put(`{"main":"` + adopted.SessionID + `"}`)
	if got := openedBy(adopted.SessionID); got != "" || s.settings(ctx).Main != adopted.SessionID {
		t.Fatalf("a conversation the owner makes main keeps its opener: %q", got)
	}
	put(`{"main":"-"}`)
	if got := openedBy(adopted.SessionID); got != "" {
		t.Fatalf("once main moved on: %q", got)
	}
	if got := openedBy(c.SessionID); got != "example-notes" {
		t.Fatalf("another conversation of the extension: %q", got)
	}

	var fromBus StartParams
	if err := json.Unmarshal([]byte(`{"text":"v","origin":"extension","origin_ref":"example-notes","opened_by":"example-notes"}`), &fromBus); err != nil {
		t.Fatal(err)
	}
	for _, p := range []StartParams{{Text: "y"}, {Text: "/new z", Origin: OriginChannel, OriginRef: "example-chat"}, fromBus} {
		c, err := s.Start(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if got := openedBy(c.SessionID); got != "" {
			t.Fatalf("%+v: opened by %q", p, got)
		}
	}

	if err := s.store().PutSetting(ctx, originsKey, map[string]any{"old": map[string]any{"machine_id": "server",
		"origin": OriginExtension, "ref": "example-notes", "by": originByStart, "at": time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	s.origins.mu.Lock()
	s.origins.loaded = false
	s.origins.mu.Unlock()
	s.publish(ctx)
	if got := openedBy("old"); got != "" {
		t.Fatalf("noted before opened_by was: %q", got)
	}
}
