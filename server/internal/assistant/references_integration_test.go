package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReferencesResolveEndToEndThroughAssistantService(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(ctx, dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(store.Close)

	now := time.Now().UTC().Truncate(time.Second)
	closedAt := now.Add(-time.Hour)
	if err := store.CreateTodo(ctx, db.TodoRow{
		ID:        "todo_1312a951a1ad634d",
		Title:     "Closed architecture survey",
		PlanID:    "plan_010203040506",
		DoneAt:    &closedAt,
		CreatedAt: now.Add(-2 * time.Hour),
		UpdatedAt: closedAt,
	}); err != nil {
		t.Fatalf("seed todo: %v", err)
	}
	if err := store.CreateTaskPlan(ctx, db.TaskPlanRow{
		ID:           "plan_010203040506",
		Conversation: "conv-main",
		State:        "started",
		Tasks:        json.RawMessage(`[{"title":"Closed architecture survey","todo_id":"todo_1312a951a1ad634d"}]`),
		CreatedAt:    now.Add(-2 * time.Hour),
		UpdatedAt:    now.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("seed plan: %v", err)
	}
	if err := store.DecisionTransaction(ctx, func(tx *db.DecisionTx) error {
		return tx.InsertDecision(db.ExternalDecision{
			ID:        "odc_fedcba987654",
			Source:    "ci.radar",
			DedupeKey: "ref/1",
			StateHash: "h1",
			State:     "completed",
			Epoch:     1,
			TodoID:    "todo_1312a951a1ad634d",
			Card:      json.RawMessage(`{"title":"Historical approval"}`),
			Evidence:  json.RawMessage(`[]`),
			CreatedAt: now.Add(-48 * time.Hour),
			UpdatedAt: now.Add(-47 * time.Hour),
		})
	}); err != nil {
		t.Fatalf("seed decision: %v", err)
	}
	archKey := runtimeListID("box-1", "agy-aa11bb22-1111-2222-3333-444444444444")
	if err := store.PutSetting(ctx, agentArchivesKey, map[string]agentArchive{
		archKey: {
			Session: proto.Session{
				MachineID: "box-1",
				SessionID: "agy-aa11bb22-1111-2222-3333-444444444444",
				Title:     "Archived agent",
				UpdatedAt: now.Add(-3 * time.Hour),
			},
			Archived:  true,
			ChangedAt: now.Add(-3 * time.Hour),
		},
	}); err != nil {
		t.Fatalf("seed archive: %v", err)
	}

	h := newFakeHub()
	h.devices = []Device{
		{ID: "box-1", Name: "Workbox", Online: true, Reachable: true},
	}
	h.sessions["box-1"] = []proto.Session{
		{
			MachineID: "box-1",
			SessionID: "codex-cc33dd44-1111-2222-3333-444444444444",
			Title:     "Active worker",
			State:     proto.StateWorking,
			Status:    proto.StatusWorking,
			UpdatedAt: now,
		},
	}
	svc := New(Options{
		Hub:   h,
		Store: func() Store { return store },
	})

	body := `{"items":[
		{"kind":"todo","raw":"todo_1312a951"},
		{"kind":"agent","raw":"codex-cc33dd44"},
		{"kind":"agent","raw":"agy-aa11bb22"},
		{"kind":"agent","raw":"codex-cc33dd44","machine":"other-box"},
		{"kind":"decision","raw":"odc_fedcba987654"},
		{"kind":"plan","raw":"plan_010203040506"}
	]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/references/resolve", strings.NewReader(body))
	req.Header.Set(RoleHeader, roleFull)
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out assistantwire.ReferencesResolveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Results) != 6 {
		t.Fatalf("got %d results, want 6", len(out.Results))
	}
	if out.Results[0].Status != assistantwire.ReferenceStatusUnique || out.Results[0].Match == nil || !out.Results[0].Match.Done {
		t.Fatalf("closed todo: %+v", out.Results[0])
	}
	if out.Results[1].Status != assistantwire.ReferenceStatusUnique || out.Results[1].Match == nil || out.Results[1].Match.ID != "codex-cc33dd44-1111-2222-3333-444444444444" {
		t.Fatalf("active agent: %+v", out.Results[1])
	}
	if out.Results[2].Status != assistantwire.ReferenceStatusUnique || out.Results[2].Match == nil || !out.Results[2].Match.Archived {
		t.Fatalf("archived agent: %+v", out.Results[2])
	}
	if out.Results[3].Status != assistantwire.ReferenceStatusNotFound {
		t.Fatalf("wrong machine must not match across machines: %+v", out.Results[3])
	}
	if out.Results[4].Status != assistantwire.ReferenceStatusUnique || out.Results[4].Match == nil || out.Results[4].Match.Title != "Historical approval" {
		t.Fatalf("historical decision: %+v", out.Results[4])
	}
	if out.Results[5].Status != assistantwire.ReferenceStatusUnique || out.Results[5].Match == nil || len(out.Results[5].Match.TodoIDs) != 1 {
		t.Fatalf("plan: %+v", out.Results[5])
	}

	// Extension role must be denied.
	extReq := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/references/resolve", strings.NewReader(`{"items":[{"kind":"todo","raw":"todo_1312a951"}]}`))
	extReq.Header.Set(RoleHeader, roleExtension)
	extRec := httptest.NewRecorder()
	svc.ServeHTTP(extRec, extReq)
	if extRec.Code != http.StatusForbidden {
		t.Fatalf("extension role got %d, want 403", extRec.Code)
	}
}
