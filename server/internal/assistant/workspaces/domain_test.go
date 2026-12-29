package workspaces

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type stubSnapshotStore struct {
	rows []managerstore.WorkspaceSnapshotRow
}

func (s *stubSnapshotStore) ListWorkspaceSnapshots(context.Context) ([]managerstore.WorkspaceSnapshotRow, error) {
	return s.rows, nil
}

func (s *stubSnapshotStore) SaveWorkspaceSnapshot(context.Context, string, json.RawMessage) error {
	return nil
}

func TestZeroDependenciesHandleGetReturns503(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	rec := httptest.NewRecorder()
	d.HandleGet(rec, httptest.NewRequest(http.MethodGet, "/api/v1/workspaces", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestNilNodeCallFallsBackToSnapshotWithoutPanic(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal([]proto.Workspace{{Source: "herdr", SourceID: "w1", Cwd: "/work/app", Title: "App"}})
	if err != nil {
		t.Fatal(err)
	}
	store := &stubSnapshotStore{rows: []managerstore.WorkspaceSnapshotRow{{
		MachineID: "box", Data: raw, UpdatedAt: time.Unix(100, 0).UTC(),
	}}}
	d := New(Dependencies{
		Store:      func() SnapshotStore { return store },
		Machines:   func() []Machine { return []Machine{{ID: "box", Online: true}} },
		HasMachine: func(id string) bool { return id == "box" },
		Clock:      func() time.Time { return time.Unix(200, 0).UTC() },
	})
	rec := httptest.NewRecorder()
	d.HandleGet(rec, httptest.NewRequest(http.MethodGet, "/api/v1/workspaces", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	var out struct {
		Workspaces []proto.Workspace `json:"workspaces"`
		Errors     []discoveryError  `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Workspaces) != 1 || out.Workspaces[0].Available || len(out.Errors) != 1 {
		t.Fatalf("fallback response = %+v", out)
	}
}

func TestCanonicalCwdAndCwdKey(t *testing.T) {
	t.Parallel()
	got, err := CanonicalCwd(`C:\Repo\a\..\b\`)
	if err != nil || got != "c:/Repo/b" {
		t.Fatalf("CanonicalCwd = %q, %v", got, err)
	}
	if _, err := CanonicalCwd("relative"); !errors.Is(err, ErrPath) {
		t.Fatalf("relative path err = %v, want ErrPath", err)
	}
	if CwdKey(`C:\Repo`) != CwdKey(`c:/repo`) || CwdKey("/Repo") == CwdKey("/repo") {
		t.Fatal("unexpected case sensitivity")
	}
}
