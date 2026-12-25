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

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type briefRunEnv struct {
	t    *testing.T
	s    *Service
	f    *fakeHub
	sess proto.Session
}

func newBriefRunEnv(t *testing.T, facts bool) *briefRunEnv {
	t.Helper()
	return newBriefRunEnvWith(t, facts, nil)
}

func newBriefRunEnvWith(t *testing.T, facts bool, setup func(*briefRunEnv)) *briefRunEnv {
	t.Helper()
	f := newFakeHub().withMachine()
	f.mu.Lock()
	f.hello.PublicURL = testWeb
	f.mu.Unlock()
	e := &briefRunEnv{t: t, f: f}
	e.s = newStorelessService(t, f)
	e.s.fleet.interactions = map[string]*pending{}
	initializeTestTodoBook(e.s)
	e.s.accept.loaded, e.s.accept.asks = true, map[string]*acceptAsk{}
	e.s.fleetUp.Store(true)
	setTasks(e.s, schedule.Task{ID: "morning", Title: "早报", Prompt: "给我今天的早报", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, Facts: facts})

	e.waiting("ix_old", "旧的问题", 90*time.Minute)
	e.waiting("ix_new", "新的问题", 5*time.Minute)
	e.verify("todo_v1", "修登录崩溃", "登录不再崩溃", 30*time.Hour)
	if setup != nil {
		setup(e)
	}

	sess, err := runNow(t, e.s, "morning")
	if err != nil {
		t.Fatal(err)
	}
	e.sess = sess
	f.setSessions("server", append(f.sessions["server"], proto.Session{SessionID: sess.SessionID, Assistant: true})...)
	f.setItems(proto.Item{ID: "u1", Role: "user", Kind: proto.KindText, Text: "⏰ 早报"},
		proto.Item{ID: "a1", Role: "assistant", Kind: proto.KindText, Text: "今天先把登录崩溃验收掉。"})
	return e
}

func (e *briefRunEnv) waiting(id, question string, age time.Duration) {
	e.s.fleet.mu.Lock()
	defer e.s.fleet.mu.Unlock()
	e.s.fleet.interactions[id] = &pending{ix: proto.Interaction{ID: id, MachineID: "server", SessionID: "ag_" + id, Kind: proto.IxQuestion,
		Questions: []proto.Question{{Question: question}}, CreatedAt: time.Now().Add(-age)}}
}

func (e *briefRunEnv) verify(id, title, changed string, age time.Duration) {
	putTestTodo(e.s, &Todo{ID: id, Title: title, Origin: "conv1"})
	e.s.accept.asks[id] = &acceptAsk{NoCard: true, AskedAt: time.Now().Add(-age), MachineID: "server",
		SessionID: "ag_" + id, Changed: changed}
}

func (e *briefRunEnv) briefItems() []FeedItem {
	e.t.Helper()
	items, _, err := e.s.feed(context.Background(), e.sess.SessionID, time.Time{})
	if err != nil {
		e.t.Fatal(err)
	}
	var out []FeedItem
	for _, it := range items {
		if it.Kind == feedBrief {
			out = append(out, it)
		}
	}
	return out
}

func TestBriefItemIsWrittenWithoutLark(t *testing.T) {
	e := newBriefRunEnv(t, true)
	items := e.briefItems()
	if len(items) != 1 || items[0].Ref != "morning" {
		t.Fatalf("brief items: %+v", items)
	}
	var b briefBody
	if err := json.Unmarshal(items[0].Body, &b); err != nil {
		t.Fatal(err)
	}
	if len(b.Waiting) != 2 || b.Waiting[0].ID != "ix_old" || !strings.Contains(b.Waiting[0].Title, "旧的问题") || b.Waiting[0].WaitedS < 5400 {
		t.Errorf("waiting: %+v", b.Waiting)
	}
	if len(b.Accept) != 1 || b.Accept[0].ID != "todo_v1" || b.Accept[0].Title != "修登录崩溃" || b.Accept[0].Detail != "登录不再崩溃" || b.Accept[0].AskedAt.IsZero() {
		t.Errorf("accept: %+v", b.Accept)
	}
	if b.Title != "早报" || b.Hours != 12 || b.Done == nil || b.Failed == nil || b.WaitingUnknown {
		t.Errorf("body: %+v", b)
	}
	raw := string(items[0].Body)
	for _, key := range []string{`"done":[]`, `"failed":[]`} {
		if !strings.Contains(raw, key) {
			t.Errorf("the body lacks %s: %s", key, raw)
		}
	}
}

func TestBriefItemIsNotWrittenWithoutFacts(t *testing.T) {
	e := newBriefRunEnv(t, false)
	if items := e.briefItems(); len(items) != 0 {
		t.Fatalf("brief items: %+v", items)
	}
}

func TestBriefAcceptRoute(t *testing.T) {
	e := newBriefRunEnv(t, true)
	var b briefBody
	if err := json.Unmarshal(e.briefItems()[0].Body, &b); err != nil {
		t.Fatal(err)
	}
	post := func(body string) int {
		rec := httptest.NewRecorder()
		e.s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/todos/todo_v1/accept", strings.NewReader(body)))
		return rec.Code
	}
	if code := post(`{}`); code != http.StatusBadRequest {
		t.Fatalf("no asked_at: %d", code)
	}
	if code := post(`{"asked_at":"2020-01-01T00:00:00Z"}`); code != http.StatusConflict || !askOf(e.s, "todo_v1").AcceptedAt.IsZero() {
		t.Fatalf("an earlier round: %d", code)
	}
	e.s.accept.mu.Lock()
	e.s.accept.asks["todo_v1"].AskedAt = b.Accept[0].AskedAt.Add(time.Minute)
	e.s.accept.mu.Unlock()
	old, _ := json.Marshal(b.Accept[0].AskedAt)
	if code := post(`{"asked_at":` + string(old) + `}`); code != http.StatusConflict || !askOf(e.s, "todo_v1").AcceptedAt.IsZero() {
		t.Fatalf("the button of the round before: %d", code)
	}
	asked, _ := json.Marshal(b.Accept[0].AskedAt.Add(time.Minute))
	if code := post(`{"asked_at":` + string(asked) + `}`); code != http.StatusOK || askOf(e.s, "todo_v1").AcceptedAt.IsZero() {
		t.Fatalf("the round that waits: %d", code)
	}
	if code := post(`{"asked_at":` + string(asked) + `}`); code != http.StatusConflict {
		t.Fatalf("pressed again: %d", code)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/todos/todo_v1/accept", strings.NewReader(`{"asked_at":`+string(asked)+`}`))
	req.Header.Set(RoleHeader, "read")
	e.s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a read-only device: %d", rec.Code)
	}
}

func TestBriefRetryAddsNoSecondItem(t *testing.T) {
	e := newBriefRunEnv(t, true)
	task, _ := taskByID(e.s, "morning")
	if _, err := e.s.sched.RunTask(task, time.Now(), time.Now(), false, true); err != nil {
		t.Fatal(err)
	}
	if n := len(e.briefItems()); n != 1 {
		t.Fatalf("%d items after the retry, want 1", n)
	}
	if _, err := e.s.sched.RunTask(task, time.Now(), time.Now(), false, false); err != nil {
		t.Fatal(err)
	}
	if n := len(e.briefItems()); n != 2 {
		t.Fatalf("%d items after another run, want 2", n)
	}
}

func TestBriefAcceptAfterARestart(t *testing.T) {
	e := newBriefEnv(t)
	asked := time.Now().Add(-30 * time.Hour).UTC()
	putTestTodo(e.s, &Todo{ID: "todo_v1", Title: "修登录崩溃", Origin: "conv1"})
	if err := e.st.PutSetting(context.Background(), acceptanceKey, map[string]*acceptAsk{"todo_v1": {NoCard: true, AskedAt: asked}}); err != nil {
		t.Fatal(err)
	}
	e.s.accept.loaded, e.s.accept.asks = false, nil
	if ok, _ := e.s.acceptTryFromBrief(context.Background(), "todo_v1", asked.Format(timeKeyLayout)); !ok.taken {
		t.Fatal("the button of the round that waits was refused before the asks were read")
	}
}
