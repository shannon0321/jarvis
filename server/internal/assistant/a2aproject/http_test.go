package a2aproject

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

func mux(d *Domain) *http.ServeMux {
	m := http.NewServeMux()
	d.RegisterRoutes(func(p string, h http.HandlerFunc) { m.HandleFunc(p, h) })
	return m
}

func get(m *http.ServeMux, path, role string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if role != "" {
		req.Header.Set(assistantwire.RoleHeader, role)
	}
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct{ Code, Error string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error == "" {
		t.Fatalf("error body %s (%v)", rec.Body, err)
	}
	return body.Code
}

// seed writes supervised to-dos into a real manager store: a (open, asked a question), b (accepted, the newest), c
// (open, a criterion met), and a to-do nobody supervises, which changed last of all.
func seed(t *testing.T) *managerstore.Store {
	t.Helper()
	ctx := context.Background()
	st, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	todo := func(id, title string, updated int, done *time.Time, doneBy string) {
		t.Helper()
		if err := st.CreateTodo(ctx, managerstore.TodoRow{ID: id, Title: title, CreatedAt: at(0), UpdatedAt: at(updated), Origin: "main",
			DoneAt: done, DoneBy: doneBy}); err != nil {
			t.Fatal(err)
		}
	}
	ledger := func(r managerstore.TodoSupervisionRow) {
		t.Helper()
		if err := st.PutTodoSupervision(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	feed := func(r managerstore.FeedRow) {
		t.Helper()
		if err := st.AppendFeed(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	todo("todo_a", "Fix the login\u202e bug", 1, nil, "")
	ledger(managerstore.TodoSupervisionRow{TodoID: "todo_a", Supervisor: "main", DoneWhen: []string{"Login works"}, UpdatedAt: at(2)})
	feed(reportRow("todo_a", "feed_a1", 3, "progress", "Found the cause"))
	feed(reportRow("todo_a", "feed_a2", 4, "question", "May I change the session TTL?"))
	feed(managerstore.FeedRow{ID: "feed_other", Conversation: "main", At: at(5), Kind: "receipt", Ref: "todo_a", Body: json.RawMessage(`{"title":"x"}`)})

	todo("todo_b", "Upgrade Go", 10, ptr(at(10)), managerstore.DoneByReview)
	ledger(managerstore.TodoSupervisionRow{TodoID: "todo_b", Supervisor: "main", DoneWhen: []string{"Builds"}, State: "accepted", UpdatedAt: at(10),
		Criteria: []managerstore.TodoCriterion{{Criterion: "Builds", State: "met", Evidence: "go build ./... ok"}},
		Reviews:  reviewsJSON(t, map[string]any{"at": at(10), "verdict": "accepted", "note": "Looks good"})})
	feed(reportRow("todo_b", "feed_b1", 9, "done", "Upgraded", "go.mod: go 1.27.1"))

	todo("todo_c", "Write docs", 5, nil, "")
	ledger(managerstore.TodoSupervisionRow{TodoID: "todo_c", Supervisor: "main", DoneWhen: []string{"README", "Guide"}, UpdatedAt: at(5),
		Criteria: []managerstore.TodoCriterion{{Criterion: "README", State: "met", Evidence: "README.md has a usage section"}}})

	todo("todo_plain", "Buy milk", 100, nil, "")
	return st
}

func TestTheOwnerReadsTheSupervisedToDosNewestFirst(t *testing.T) {
	t.Parallel()
	st := seed(t)
	m := mux(New(Dependencies{Store: func() Store { return st }, Clock: fixedClock{at(60)}}))
	rec := get(m, "/api/v1/a2a/projections", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Tasks []struct {
			Task      json.RawMessage `json:"task"`
			Title     string          `json:"title"`
			UpdatedAt string          `json:"updated_at"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, p := range page.Tasks {
		order = append(order, p.Title+"@"+p.UpdatedAt)
	}
	if want := "Upgrade Go@2026-12-10T12:10:00Z,Write docs@2026-12-10T12:05:00Z,Fix the login bug@2026-12-10T12:02:00Z"; strings.Join(order, ",") != want {
		t.Fatalf("order %v, want %s", order, want)
	}
	var upgrade, login struct {
		ID     string `json:"id"`
		Status struct {
			State   string `json:"state"`
			Message *struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"message"`
		} `json:"status"`
		Artifacts []struct {
			ArtifactID string `json:"artifactId"`
		} `json:"artifacts"`
		History []struct {
			MessageID string `json:"messageId"`
		} `json:"history"`
	}
	if json.Unmarshal(page.Tasks[0].Task, &upgrade) != nil || json.Unmarshal(page.Tasks[2].Task, &login) != nil {
		t.Fatalf("tasks %s", rec.Body)
	}
	if upgrade.ID != "todo:todo_b" || upgrade.Status.State != "TASK_STATE_COMPLETED" || upgrade.Status.Message.Parts[0].Text != "Upgraded" ||
		len(upgrade.Artifacts) != 2 || upgrade.Artifacts[0].ArtifactID != "criterion-1" || upgrade.Artifacts[1].ArtifactID != "review" {
		t.Fatalf("the accepted to-do: %s", page.Tasks[0].Task)
	}
	if login.ID != "todo:todo_a" || login.Status.State != "TASK_STATE_INPUT_REQUIRED" || len(login.History) != 2 ||
		login.History[0].MessageID != "feed_a1" || login.History[1].MessageID != "feed_a2" || len(login.Artifacts) != 0 {
		t.Fatalf("the to-do with a question: %s", page.Tasks[2].Task)
	}

	rec = get(m, "/api/v1/a2a/projections?limit=2", "full")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Tasks) != 2 || page.Tasks[1].Title != "Write docs" {
		t.Fatalf("limit 2: %d %s", rec.Code, rec.Body)
	}
}

func TestOnlyAFullDeviceReadsTheProjections(t *testing.T) {
	t.Parallel()
	m := mux(New(Dependencies{Store: func() Store { return &fakeStore{} }}))
	for _, role := range []string{"scoped", "extension", "read", "FULL"} {
		rec := get(m, "/api/v1/a2a/projections", role)
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != CodeForbidden {
			t.Errorf("role %q: %d %s", role, rec.Code, rec.Body)
		}
	}
	for _, role := range []string{"", "full"} {
		if rec := get(m, "/api/v1/a2a/projections", role); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"tasks":[]}` {
			t.Errorf("role %q: %d %s", role, rec.Code, rec.Body)
		}
	}
}

func TestTheLimitIsAWholeNumberFromOneTo200(t *testing.T) {
	t.Parallel()
	st := &fakeStore{}
	for i := range 250 {
		id := fmt.Sprintf("todo_%03d", i)
		st.todos = append(st.todos, managerstore.TodoRow{ID: id, UpdatedAt: at(i)})
		st.ledgers = append(st.ledgers, managerstore.TodoSupervisionRow{TodoID: id})
	}
	m := mux(New(Dependencies{Store: func() Store { return st }}))
	for _, q := range []string{"limit=0", "limit=201", "limit=-1", "limit=abc", "limit=1.5", "limit=0050", "limit=%2B5", "limit=1&limit=2", "limit=99999999999999999999"} {
		rec := get(m, "/api/v1/a2a/projections?"+q, "")
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != CodeInvalid {
			t.Errorf("%s: %d %s", q, rec.Code, rec.Body)
		}
	}
	for q, want := range map[string]int{"": DefaultLimit, "limit=": DefaultLimit, "limit=1": 1, "limit=200": 200, "limit=050": 50} {
		rec := get(m, "/api/v1/a2a/projections?"+q, "")
		var page Page
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Tasks) != want {
			t.Errorf("%q: %d, %d tasks, want %d", q, rec.Code, len(page.Tasks), want)
			continue
		}
		if page.Tasks[0].Task.ID != "todo:todo_249" {
			t.Errorf("%q: first %s, want the newest", q, page.Tasks[0].Task.ID)
		}
	}
	if reads := st.feedReads(); !slices.Equal(reads[0], []string{"report"}) {
		t.Fatalf("feed reads %v", reads[0])
	}
}

func TestTheRouteSaysWhenItCannotRead(t *testing.T) {
	t.Parallel()
	for name, store := range map[string]func() Store{"no store getter": nil, "no store yet": func() Store { return nil }} {
		rec := get(mux(New(Dependencies{Store: store})), "/api/v1/a2a/projections", "")
		if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != CodeUnavailable {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	var mu sync.Mutex
	var logged []string
	broken := &fakeStore{todos: []managerstore.TodoRow{{ID: "todo_1"}}, ledgers: []managerstore.TodoSupervisionRow{{TodoID: "todo_1"}}, feedErr: errors.New("disk I/O error")}
	d := New(Dependencies{Store: func() Store { return broken }, Logf: func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(f, a...))
	}})
	if rec := get(mux(d), "/api/v1/a2a/projections", ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("a failed read: %d %s", rec.Code, rec.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logged) != 1 || !strings.Contains(logged[0], "a2aproject: list: disk I/O error") {
		t.Fatalf("logged %q", logged)
	}
}

func TestTheRouteIsTheWireOne(t *testing.T) {
	t.Parallel()
	var got []string
	New(Dependencies{}).RegisterRoutes(func(p string, _ http.HandlerFunc) { got = append(got, p) })
	if !slices.Equal(got, []string{assistantwire.A2AProjectionsRoute}) || !slices.Contains(assistantwire.Routes, assistantwire.A2AProjectionsRoute) {
		t.Fatalf("registered %v", got)
	}
}

// fakeStore keeps to-dos and ledgers in memory and records the feed reads.
type fakeStore struct {
	mu      sync.Mutex
	todos   []managerstore.TodoRow
	ledgers []managerstore.TodoSupervisionRow
	reads   [][]string
	feedErr error
}

func (f *fakeStore) ListTodos(context.Context) ([]managerstore.TodoRow, error) { return f.todos, nil }

func (f *fakeStore) ListTodoSupervision(context.Context) ([]managerstore.TodoSupervisionRow, error) {
	return f.ledgers, nil
}

func (f *fakeStore) FeedByRef(_ context.Context, _ string, kinds []string, limit int) ([]managerstore.FeedRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if limit != maxHistory {
		return nil, fmt.Errorf("limit %d", limit)
	}
	f.reads = append(f.reads, slices.Clone(kinds))
	return nil, f.feedErr
}

func (f *fakeStore) feedReads() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reads)
}
