package assistant

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The to-do waiting for the owner carries its open ask (#2056): what the briefing's `accept[]` row says of it, so the apps
// can show the recommendation and take it with POST /api/v1/todos/{id}/accept.

// listedTodos is GET /api/v1/todos as the apps read it: each to-do as JSON, by id.
func listedTodos(t *testing.T, s *Service) map[string]map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/todos", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/todos: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Todos []map[string]any `json:"todos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, x := range out.Todos {
		id, _ := x["id"].(string)
		byID[id] = x
	}
	return byID
}

// listedAsk is the `ask` of to-do id in GET /api/v1/todos (nil: none).
func listedAsk(t *testing.T, s *Service, id string) map[string]any {
	t.Helper()
	x, ok := listedTodos(t, s)[id]
	if !ok {
		t.Fatalf("to-do %s is not listed", id)
	}
	ask, _ := x["ask"].(map[string]any)
	if _, there := x["ask"]; there && ask == nil {
		t.Fatalf("to-do %s: ask %v", id, x["ask"])
	}
	return ask
}

// A conclusion that only tells (done, cannot be done) is an ask too, without a recommendation; the to-dos nobody waits on
// have none.
func TestTodoListCarriesAConclusionWithoutRecommendation(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	other, err := s.createPlainTodo(t.Context(), "买牛奶", "", managerstore.TodoEdit{})
	if err != nil {
		t.Fatal(err)
	}
	waitsForReview(t, s, f, todo.ID, "查了，做不了")
	judgeConcluded(t, s, todo.ID)
	ask := listedAsk(t, s, todo.ID)
	if ask == nil || ask["outcome"] != "cannot" || ask["verdict"] != "⛔ 做不了：对方接口不对外开放" || ask["asked_at"] == nil {
		t.Fatalf("ask %v", ask)
	}
	if _, there := ask["recommend"]; there {
		t.Fatalf("a recommendation on a conclusion that only tells: %v", ask)
	}
	if ask := listedAsk(t, s, other.ID); ask != nil {
		t.Fatalf("a plain to-do has an ask: %v", ask)
	}
}

// decidePushes are the "decide" pushes asked of the hub, as JSON (what goes over the bus).
func decidePushes(t *testing.T, f *fakeHub) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, n := range f.pushed() {
		if n.Kind != "decide" {
			continue
		}
		raw, _ := json.Marshal(n)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		out = append(out, m)
	}
	return out
}

// How risky answering an ask is (askRisk): open when it cannot be undone or other people will see it, or when Persona
// would take it at a deadline it cannot undo, also once that deadline was handled; else safe, a Please verify too.
func TestAskRisk(t *testing.T) {
	deadline := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		a    acceptAsk
		want string
	}{
		{"a call on priority", acceptAsk{Outcome: outcomeDecide, WhyOwner: whyPriority}, assistantwire.OwnerAskRiskSafe},
		{"taken at a deadline it can undo", acceptAsk{Outcome: outcomeDecide, WhyOwner: whyAcceptance, Deadline: deadline,
			Reversible: true}, assistantwire.OwnerAskRiskSafe},
		{"cannot be undone", acceptAsk{Outcome: outcomeDecide, WhyOwner: whyIrreversible}, assistantwire.OwnerAskRiskOpen},
		{"others will see it", acceptAsk{Outcome: outcomeDecide, WhyOwner: whyVisible, Deadline: deadline, Reversible: true},
			assistantwire.OwnerAskRiskOpen},
		{"taken at a deadline it cannot undo", acceptAsk{Outcome: outcomeDecide, WhyOwner: whyPriority, Deadline: deadline},
			assistantwire.OwnerAskRiskOpen},
		{"that deadline handled", acceptAsk{Outcome: outcomeDecide, WhyOwner: whyPriority, Deadline: deadline,
			DueAt: deadline}, assistantwire.OwnerAskRiskOpen},
		{"a Please verify", acceptAsk{}, assistantwire.OwnerAskRiskSafe},
	} {
		if got := askRisk(&tc.a); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

// The shared To-dos fixtures (spec/fixtures/todo-view, spec/fixtures/todo-counts) list each ask's risk as the manager
// would (askRisk): the view reads it as listed, so a case could otherwise state a risk the manager never gives and
// still pass. Every ask a case's input lists, steps included, is checked wherever what it lists tells the answer.
func TestTodoFixturesListTheManagersRisk(t *testing.T) {
	type listed struct {
		Outcome   string     `json:"outcome"`
		WhyOwner  string     `json:"why_owner"`
		Recommend string     `json:"recommend"`
		Deadline  *time.Time `json:"deadline"`
		Default   string     `json:"default"`
		Risk      string     `json:"risk"`
	}
	// fixtureAsk is an acceptance ask todoAsks lists as l, and whether l says enough to tell its risk: a listed
	// deadline taken by default can be undone, one never taken though it recommends an option cannot (todoAsks lists
	// that only then), and with neither a deadline nor a default it had none. A deadline listed without its default (a
	// fixture's shorthand), or a default of never alone (a handled deadline, or no recommendation), could be either.
	fixtureAsk := func(l listed) (acceptAsk, bool) {
		a := acceptAsk{Outcome: l.Outcome, WhyOwner: l.WhyOwner}
		switch {
		case neverDefault(l.WhyOwner):
		case l.Deadline != nil && l.Default == defaultTaken:
			a.Deadline, a.Reversible = *l.Deadline, true
		case l.Deadline != nil && l.Default == defaultNever && l.Recommend != "":
			a.Deadline = *l.Deadline
		case l.Deadline == nil && l.Default == "":
		default:
			return a, false
		}
		return a, true
	}
	checked := map[string]int{}
	for _, file := range []string{"todo-view/todo_view.json", "todo-counts/todo_counts.json"} {
		raw, err := os.ReadFile("../../../spec/fixtures/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Cases []struct {
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"cases"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		for _, c := range doc.Cases {
			var in struct {
				Todo  *struct{ Ask *listed }  `json:"todo"`
				Steps []struct{ Ask *listed } `json:"steps"`
				Todos []struct{ Ask *listed } `json:"todos"`
			}
			if err := json.Unmarshal(c.Input, &in); err != nil {
				t.Fatalf("%s %s: %v", file, c.Name, err)
			}
			asks := []*listed{}
			if in.Todo != nil {
				asks = append(asks, in.Todo.Ask)
			}
			for _, r := range append(in.Steps, in.Todos...) {
				asks = append(asks, r.Ask)
			}
			for _, l := range asks {
				if l == nil {
					continue
				}
				a, told := fixtureAsk(*l)
				if !told {
					continue
				}
				if want := askRisk(&a); l.Risk != want {
					t.Errorf("%s %s: the ask lists risk %q, the manager gives %q", file, c.Name, l.Risk, want)
				}
				checked[c.Name]++
			}
		}
	}
	for _, name := range []string{"decision_safe_choice", "decision_irreversible_open", "decision_visible_to_others_open",
		"ranked_list"} {
		if checked[name] == 0 {
			t.Errorf("%s: no listed ask was checked", name)
		}
	}
}
