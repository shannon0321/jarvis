package decisions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func serve(t *testing.T, f *fixture) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	f.d.RegisterRoutes(func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, h) })
	return mux
}

func call(mux *http.ServeMux, method, path, role, body string) (*httptest.ResponseRecorder, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if role != "" {
		req.Header.Set(assistantwire.RoleHeader, role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestDecisionListKeepsPendingQuestionsAheadOfTheHistoryCutoff(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	liveTodo(f, "waiting")
	ctx := t.Context()
	want := map[string]string{}
	for _, todo := range []string{"", "waiting"} {
		res, err := f.d.Request(ctx, RequestArgs{Question: "When?", Options: []string{"Now", "Tomorrow"}, TodoID: todo})
		if err != nil {
			t.Fatal(err)
		}
		want[res.Decision.ID] = todo
	}
	// A full day's newer history must not evict either unanswered question.
	f.clock.Advance(time.Hour)
	now := f.clock.Now()
	if err := f.store.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		for i := range 201 {
			id := fmt.Sprintf("past-%03d", i)
			if err := tx.InsertDecision(managerstore.ExternalDecision{ID: id, Source: "example", DedupeKey: id,
				State: StateCompleted, Epoch: 1, ClosedAt: &now, CreatedAt: now, UpdatedAt: now}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec, _ := call(serve(t, f), "GET", "/api/v1/decisions", "full", "")
	var list struct{ Decisions []Decision }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("list: status %d, error %v", rec.Code, err)
	}
	closed := 0
	for _, d := range list.Decisions {
		if d.State == StateCompleted {
			closed++
			continue
		}
		todo, ok := want[d.ID]
		if !ok || d.State != StatePending || d.TodoID != todo || len(d.Card.Actions) != 2 || d.Card.Actions[1].Label != "Tomorrow" {
			t.Fatalf("unexpected question %s: state %s, todo %q, actions %d", d.ID, d.State, d.TodoID, len(d.Card.Actions))
		}
		delete(want, d.ID)
	}
	if len(want) != 0 || closed != 200 {
		t.Fatalf("missing %d pending questions, returned %d closed decisions", len(want), closed)
	}
}

func TestASourceRaisesAndWithdrawsButOnlyTheOwnerDecides(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	mux := serve(t, f)
	card, _ := json.Marshal(approvalCard("Release 7"))
	body := `{"state_hash":"h1","card":` + string(card) + `}`
	rec, out := call(mux, "PUT", "/api/v1/decisions/release-radar/cn%2F88921", "scoped", body)
	if rec.Code != http.StatusCreated || out["created"] != true {
		t.Fatalf("raise: %d %s", rec.Code, rec.Body)
	}
	decision := out["decision"].(map[string]any)
	if decision["dedupe_key"] != "cn/88921" {
		t.Fatalf("the key lost its slash: %v", decision["dedupe_key"])
	}
	id := decision["id"].(string)
	if rec, out = call(mux, "PUT", "/api/v1/decisions/release-radar/cn%2F88921", "scoped", body); rec.Code != http.StatusOK || out["changed"] != false {
		t.Fatalf("the same hash again: %d %s", rec.Code, rec.Body)
	}
	if rec, _ = call(mux, "POST", "/api/v1/decisions/"+id+"/resolve", "scoped", `{"action_id":"approve","expected_state_hash":"h1"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("a source resolved the owner's decision: %d", rec.Code)
	}
	if rec, _ = call(mux, "GET", "/api/v1/decisions", "scoped", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("a source listed the owner's decisions: %d", rec.Code)
	}
	for _, role := range []string{"guest", "extension"} {
		if rec, _ = call(mux, "PUT", "/api/v1/decisions/release-radar/x", role, body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s raised a decision: %d", role, rec.Code)
		}
	}
	rec, out = call(mux, "POST", "/api/v1/decisions/"+id+"/resolve", "", `{"action_id":"approve","expected_state_hash":"stale"}`)
	if rec.Code != http.StatusConflict || out["code"] != CodeStateChanged || out["decision"] == nil {
		t.Fatalf("a stale pick: %d %s", rec.Code, rec.Body)
	}
	rec, out = call(mux, "POST", "/api/v1/decisions/batch-resolve", "full", `{"items":[{"id":"`+id+`","action_id":"approve","expected_state_hash":"h1"}]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"executing"`) {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body)
	}
	rec, _ = call(mux, "POST", "/api/v1/decisions/release-radar/cn%2F88921/withdraw", "scoped", `{"resolution":"resolved_externally","evidence_summary":"approved on the web"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"withdrawn"`) {
		t.Fatalf("withdraw: %d %s", rec.Code, rec.Body)
	}
	rec, out = call(mux, "GET", "/api/v1/decisions", "", "")
	if list, _ := out["decisions"].([]any); rec.Code != http.StatusOK || len(list) != 1 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec, _ = call(mux, "PUT", "/api/v1/decisions/release-radar/x", "scoped", `{"state_hash":"h","card":{},"surprise":1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown fields were taken: %d", rec.Code)
	}
}
