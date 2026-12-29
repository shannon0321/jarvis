package references_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/references"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeClock struct{ now time.Time }

func (c fakeClock) Now() time.Time { return c.now }

type fakeStore struct {
	archives    []managerstore.SessionArchive
	archivesErr error
	decisions   map[string]managerstore.ExternalDecision
	decisionErr error
	plans       map[string]*managerstore.TaskPlanRow
	planErr     error
	todos       []managerstore.TodoRow
	todosErr    error
	todoAgents  []managerstore.TodoAgentRow
	supervision []managerstore.TodoSupervisionRow
}

func (f *fakeStore) SessionArchives(_ context.Context, machine string) ([]managerstore.SessionArchive, error) {
	var rows []managerstore.SessionArchive
	for _, row := range f.archives {
		if row.Session.MachineID == machine {
			rows = append(rows, row)
		}
	}
	return rows, f.archivesErr
}

func (f *fakeStore) ExternalDecision(_ context.Context, id string) (managerstore.ExternalDecision, bool, error) {
	if f.decisionErr != nil {
		return managerstore.ExternalDecision{}, false, f.decisionErr
	}
	row, ok := f.decisions[id]
	return row, ok, nil
}

func (f *fakeStore) TaskPlan(_ context.Context, id string) (*managerstore.TaskPlanRow, error) {
	if f.planErr != nil {
		return nil, f.planErr
	}
	row, ok := f.plans[id]
	if !ok {
		return nil, managerstore.ErrTaskPlanNotFound
	}
	return row, nil
}

func (f *fakeStore) ListTodos(context.Context) ([]managerstore.TodoRow, error) {
	if f.todosErr != nil {
		return nil, f.todosErr
	}
	return append([]managerstore.TodoRow(nil), f.todos...), nil
}

func (f *fakeStore) ListAllTodoAgents(context.Context) ([]managerstore.TodoAgentRow, error) {
	return append([]managerstore.TodoAgentRow(nil), f.todoAgents...), nil
}

func (f *fakeStore) ListTodoSupervision(context.Context) ([]managerstore.TodoSupervisionRow, error) {
	return append([]managerstore.TodoSupervisionRow(nil), f.supervision...), nil
}

type fakeSource struct {
	machines         []assistantwire.Device
	machinesComplete bool
	sessions         map[string][]proto.Session
	sessionComplete  map[string]bool
	sessionErr       map[string]error
	deleted          map[[2]string]bool
}

func (f *fakeSource) Machines(context.Context) ([]assistantwire.Device, bool) {
	return f.machines, f.machinesComplete
}

func (f *fakeSource) Sessions(_ context.Context, machineID string) ([]proto.Session, bool, error) {
	if err := f.sessionErr[machineID]; err != nil {
		return nil, false, err
	}
	complete := true
	if v, ok := f.sessionComplete[machineID]; ok {
		complete = v
	}
	return f.sessions[machineID], complete, nil
}

func (f *fakeSource) IsDeleted(_ context.Context, machineID, sessionID string) bool {
	return f.deleted[[2]string{machineID, sessionID}]
}

func TestResolveTodosExactPrefixClosedAndAmbiguous(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	closedAt := now.Add(-2 * time.Hour)
	store := &fakeStore{
		todos: []managerstore.TodoRow{
			{ID: "todo_1312a951a1ad634d", Title: "Architecture study", DoneAt: &closedAt, UpdatedAt: closedAt},
			{ID: "todo_abcdef0111111111", Title: "First prefix hit", UpdatedAt: now.Add(-time.Hour)},
			{ID: "todo_abcdef0122222222", Title: "Second prefix hit", UpdatedAt: now},
			{ID: "ask_1312a951a1ad634d", Title: "Internal ask", UpdatedAt: now},
		},
	}
	dom := references.New(references.Dependencies{
		Store: func() references.Store { return store },
		Clock: fakeClock{now: now},
	})
	resp, err := dom.Resolve(context.Background(), assistantwire.ReferencesResolveRequest{
		Items: []assistantwire.ReferenceQuery{
			{Kind: assistantwire.ReferenceKindTodo, Raw: "todo_1312a951"},
			{Kind: assistantwire.ReferenceKindTodo, Raw: "todo_1312a951a1ad634d"},
			{Kind: assistantwire.ReferenceKindTodo, Raw: "todo_abcdef01"},
			{Kind: assistantwire.ReferenceKindTodo, Raw: "todo_1312a95"}, // 7 hex: too short
		},
	})
	if err != nil {
		t.Fatalf("Resolve error: %v", err)
	}
	if len(resp.Results) != 4 {
		t.Fatalf("got %d results, want 4", len(resp.Results))
	}
	if r := resp.Results[0]; r.Status != assistantwire.ReferenceStatusUnique || !r.Complete || r.Match == nil || r.Match.ID != "todo_1312a951a1ad634d" || !r.Match.Done || r.Match.Status != "done" {
		t.Fatalf("closed todo prefix result = %+v", r)
	}
	if r := resp.Results[1]; r.Status != assistantwire.ReferenceStatusUnique || r.Match == nil || r.Match.Title != "Architecture study" {
		t.Fatalf("exact closed todo result = %+v", r)
	}
	if r := resp.Results[2]; r.Status != assistantwire.ReferenceStatusAmbiguous || !r.Complete || r.Match != nil || len(r.Candidates) != 2 || r.Candidates[0].ID != "todo_abcdef0122222222" {
		t.Fatalf("ambiguous todo prefix result = %+v", r)
	}
	if r := resp.Results[3]; r.Status != assistantwire.ReferenceStatusNotFound || !r.Complete {
		t.Fatalf("too-short todo prefix result = %+v", r)
	}
}

func TestResolveAgentsCrossMachinePrefixWrongMachineAndArchived(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	aliased := proto.Session{
		MachineID: "box-a",
		SessionID: "agy-cafe0001-1111-2222-3333-444444444444",
		Title:     "Primary worker",
		State:     proto.StateWorking,
		Status:    proto.StatusWorking,
		UpdatedAt: now,
	}
	aliased.SetAliases([]string{"pane-alias-99998888"})

	store := &fakeStore{
		archives: []managerstore.SessionArchive{{
			Session: managerstore.ArchiveSummary{
				MachineID: "box-b",
				SessionID: "codex-deadbeef-1111-2222-3333-444444444444",
				Title:     "Archived codex worker",
				UpdatedAt: now.Add(-3 * time.Hour),
			},
			Archived:  true,
			ChangedAt: now.Add(-2 * time.Hour),
		}},
	}
	src := &fakeSource{
		machinesComplete: true,
		machines: []assistantwire.Device{
			{ID: "box-a", Name: "Alpha", SSHHost: "alpha.example", Online: true, Reachable: true},
			{ID: "box-b", Name: "Beta", Online: true, Reachable: true},
		},
		sessions: map[string][]proto.Session{
			"box-a": {
				aliased,
				{
					MachineID: "box-a",
					SessionID: "shared99-aaaa-1111-2222-333333333333",
					Title:     "Alpha shared prefix",
					State:     proto.StateIdle,
					Status:    proto.StatusIdle,
					UpdatedAt: now.Add(-time.Minute),
				},
			},
			"box-b": {
				{
					MachineID: "box-b",
					SessionID: "shared99-bbbb-1111-2222-333333333333",
					Title:     "Beta shared prefix",
					State:     proto.StateUnread,
					Status:    proto.StatusDone,
					UpdatedAt: now,
				},
			},
		},
	}
	dom := references.New(references.Dependencies{
		Store:  func() references.Store { return store },
		Source: src,
		Clock:  fakeClock{now: now},
	})
	resp, err := dom.Resolve(context.Background(), assistantwire.ReferencesResolveRequest{
		Items: []assistantwire.ReferenceQuery{
			// Cross-machine ambiguous prefix
			{Kind: assistantwire.ReferenceKindAgent, Raw: "shared99"},
			// Machine-qualified prefix disambiguates by display name (case-insensitive)
			{Kind: assistantwire.ReferenceKindAgent, Raw: "shared99", Machine: "alpha"},
			// Wrong machine MUST NOT cross-machine correct to box-a
			{Kind: assistantwire.ReferenceKindAgent, Raw: "agy-cafe0001-1111-2222-3333-444444444444", Machine: "unknown-box"},
			// Archived session resolves read-only with Archived=true and Offline=true
			{Kind: assistantwire.ReferenceKindAgent, Raw: "codex-deadbeef"},
			// Alias resolves to canonical session ID
			{Kind: assistantwire.ReferenceKindAgent, Raw: "pane-alias-99998888"},
		},
	})
	if err != nil {
		t.Fatalf("Resolve error: %v", err)
	}
	if r := resp.Results[0]; r.Status != assistantwire.ReferenceStatusAmbiguous || !r.Complete || len(r.Candidates) != 2 {
		t.Fatalf("cross-machine prefix result = %+v", r)
	}
	if r := resp.Results[1]; r.Status != assistantwire.ReferenceStatusUnique || !r.Complete || r.Match == nil || r.Match.MachineID != "box-a" || r.Match.MachineName != "Alpha" {
		t.Fatalf("machine-scoped prefix result = %+v", r)
	}
	if r := resp.Results[2]; r.Status != assistantwire.ReferenceStatusNotFound || r.Match != nil || len(r.Candidates) != 0 {
		t.Fatalf("wrong machine must not fall back across machines: %+v", r)
	}
	if r := resp.Results[3]; r.Status != assistantwire.ReferenceStatusUnique || !r.Complete || r.Match == nil || !r.Match.Archived || !r.Match.Offline || r.Match.ID != "codex-deadbeef-1111-2222-3333-444444444444" {
		t.Fatalf("archived session result = %+v", r)
	}
	if r := resp.Results[4]; r.Status != assistantwire.ReferenceStatusUnique || r.Match == nil || r.Match.ID != aliased.SessionID {
		t.Fatalf("alias result = %+v", r)
	}
}

func TestResolveAgentUsesConversationStateOnReachableMachine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		reachable bool
		state     string
		want      string
	}{
		{"idle stop seen", true, proto.StateIdle, proto.StateIdle},
		{"idle stop unread", true, proto.StateUnread, proto.StateUnread},
		{"stopped", true, proto.StateOffline, proto.StateOffline},
		{"unreachable machine", false, proto.StateUnread, proto.StateOffline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const machine, session = "box", "agent-example"
			dom := references.New(references.Dependencies{Source: &fakeSource{
				machinesComplete: true,
				machines:         []assistantwire.Device{{ID: machine, Reachable: tc.reachable}},
				sessions: map[string][]proto.Session{machine: {
					{MachineID: machine, SessionID: session, State: tc.state, Status: proto.StatusOffline},
				}},
			}})
			resp, err := dom.Resolve(t.Context(), assistantwire.ReferencesResolveRequest{
				Items: []assistantwire.ReferenceQuery{{Kind: assistantwire.ReferenceKindAgent, Machine: machine, Raw: session}},
			})
			if err != nil {
				t.Fatal(err)
			}
			match := resp.Results[0].Match
			if match == nil || match.Status != tc.want || match.Offline != (tc.want == proto.StateOffline) {
				t.Fatalf("match = %+v, want status %q", match, tc.want)
			}
		})
	}
}

func TestResolveIncompleteCoverageNeverPretendsSingleHitIsGloballyUnique(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	store := &fakeStore{
		archives: []managerstore.SessionArchive{{
			Session: managerstore.ArchiveSummary{
				MachineID: "box-offline",
				SessionID: "agy-11223344-aaaa-bbbb-cccc-ddddeeeeffff",
				Title:     "Archived on offline machine",
				UpdatedAt: now.Add(-time.Hour),
			},
			Archived:  true,
			ChangedAt: now.Add(-time.Hour),
		}},
	}
	src := &fakeSource{
		machinesComplete: true,
		machines: []assistantwire.Device{
			{ID: "box-online", Name: "Online", Online: true, Reachable: true},
			{ID: "box-offline", Name: "Offline", Online: false, Reachable: false},
		},
		sessions: map[string][]proto.Session{
			"box-online": {
				{
					MachineID: "box-online",
					SessionID: "feedcafe-1111-2222-3333-444444444444",
					Title:     "Online hit",
					State:     proto.StateIdle,
					Status:    proto.StatusIdle,
					UpdatedAt: now,
				},
			},
		},
	}
	dom := references.New(references.Dependencies{
		Store:  func() references.Store { return store },
		Source: src,
		Clock:  fakeClock{now: now},
	})
	resp, err := dom.Resolve(context.Background(), assistantwire.ReferencesResolveRequest{
		Items: []assistantwire.ReferenceQuery{
			// Single prefix hit on online box while another machine is offline -> MUST be ambiguous + complete=false
			{Kind: assistantwire.ReferenceKindAgent, Raw: "feedcafe"},
			// Single prefix hit on specified offline box -> MUST be ambiguous + complete=false
			{Kind: assistantwire.ReferenceKindAgent, Raw: "agy-11223344", Machine: "box-offline"},
			// Exact full session ID on specified offline box -> primary key match is unique, complete=false, archived+offline preserved
			{Kind: assistantwire.ReferenceKindAgent, Raw: "agy-11223344-aaaa-bbbb-cccc-ddddeeeeffff", Machine: "box-offline"},
		},
	})
	if err != nil {
		t.Fatalf("Resolve error: %v", err)
	}
	if r := resp.Results[0]; r.Status != assistantwire.ReferenceStatusAmbiguous || r.Complete || r.Match != nil || len(r.Candidates) != 1 {
		t.Fatalf("incomplete cross-machine prefix must not claim unique: %+v", r)
	}
	if r := resp.Results[1]; r.Status != assistantwire.ReferenceStatusAmbiguous || r.Complete || r.Match != nil || len(r.Candidates) != 1 || !r.Candidates[0].Archived {
		t.Fatalf("incomplete offline-machine prefix must not claim unique: %+v", r)
	}
	if r := resp.Results[2]; r.Status != assistantwire.ReferenceStatusUnique || r.Complete || r.Match == nil || !r.Match.Archived || !r.Match.Offline {
		t.Fatalf("exact offline archived machine/session result = %+v", r)
	}
}

func TestResolveArchiveFailureMarksIncompleteAndExcludesDeletedSessions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	store := &fakeStore{archivesErr: errors.New("storage busy")}
	src := &fakeSource{
		machinesComplete: true,
		machines:         []assistantwire.Device{{ID: "box-a", Name: "Alpha", Online: true, Reachable: true}},
		sessions: map[string][]proto.Session{
			"box-a": {
				{MachineID: "box-a", SessionID: "dead1111-2222-3333-4444-555555555555", Title: "Live hit", State: proto.StateIdle, UpdatedAt: now},
				{MachineID: "box-a", SessionID: "gone2222-2222-3333-4444-555555555555", Title: "Deleted", State: proto.StateIdle, UpdatedAt: now},
			},
		},
		deleted: map[[2]string]bool{
			{"box-a", "gone2222-2222-3333-4444-555555555555"}: true,
		},
	}
	dom := references.New(references.Dependencies{
		Store:  func() references.Store { return store },
		Source: src,
		Clock:  fakeClock{now: now},
	})
	resp, err := dom.Resolve(context.Background(), assistantwire.ReferencesResolveRequest{
		Items: []assistantwire.ReferenceQuery{
			{Kind: assistantwire.ReferenceKindAgent, Raw: "dead1111"},
			{Kind: assistantwire.ReferenceKindAgent, Raw: "gone2222-2222-3333-4444-555555555555"},
		},
	})
	if err != nil {
		t.Fatalf("Resolve error: %v", err)
	}
	if r := resp.Results[0]; r.Status != assistantwire.ReferenceStatusAmbiguous || r.Complete || r.Match != nil || len(r.Candidates) != 1 {
		t.Fatalf("archive error must mark incomplete and avoid unique: %+v", r)
	}
	if r := resp.Results[1]; r.Status != assistantwire.ReferenceStatusNotFound || r.Complete {
		t.Fatalf("deleted session must stay excluded: %+v", r)
	}
}

func TestResolveDecisionsAndPlansAgainstSQLiteWithoutMutatingArchives(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(store.Close)

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	pastSnooze := now.Add(-5 * time.Minute)
	if err := store.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		if err := tx.InsertDecision(managerstore.ExternalDecision{
			ID:        "odc_a1b2c3d4e5f6",
			Source:    "ci.radar",
			DedupeKey: "deploy/1",
			StateHash: "h1",
			State:     "completed",
			Epoch:     1,
			TodoID:    "todo_1111222233334444",
			Card:      json.RawMessage(`{"title":"Approve canary release"}`),
			Evidence:  json.RawMessage(`[]`),
			CreatedAt: now.Add(-48 * time.Hour),
			UpdatedAt: now.Add(-47 * time.Hour),
		}); err != nil {
			return err
		}
		return tx.InsertDecision(managerstore.ExternalDecision{
			ID:          "odc_112233445566",
			Source:      "ci.radar",
			DedupeKey:   "deploy/2",
			StateHash:   "h2",
			State:       "snoozed",
			SnoozeUntil: &pastSnooze,
			Epoch:       1,
			Card:        json.RawMessage(`{"title":"Expired snooze check"}`),
			Evidence:    json.RawMessage(`[]`),
			CreatedAt:   now.Add(-time.Hour),
			UpdatedAt:   now.Add(-30 * time.Minute),
		})
	}); err != nil {
		t.Fatalf("seed decisions: %v", err)
	}
	if err := store.CreateTodo(ctx, managerstore.TodoRow{
		ID:        "todo_1111222233334444",
		Title:     "Ship canary",
		PlanID:    "plan_aabbccddeeff",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed todo: %v", err)
	}
	if err := store.CreateTaskPlan(ctx, managerstore.TaskPlanRow{
		ID:           "plan_aabbccddeeff",
		Conversation: "conv-main",
		State:        "started",
		Tasks:        json.RawMessage(`[{"title":"Ship canary","todo_id":"todo_1111222233334444"},{"title":"Follow-up verify","reuse_todo":"todo_5555666677778888"}]`),
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("seed plan: %v", err)
	}
	if err := store.PutSessionArchives(ctx, []managerstore.SessionArchive{{
		Session: managerstore.ArchiveSummary{
			MachineID: "box-a",
			SessionID: "agy-99887766-1111-2222-3333-444444444444",
			Title:     "Kept archived",
			UpdatedAt: now.Add(-time.Hour),
		},
		Archived:  true,
		ChangedAt: now.Add(-time.Hour),
	}}, nil); err != nil {
		t.Fatalf("seed archive: %v", err)
	}

	src := &fakeSource{
		machinesComplete: true,
		machines:         []assistantwire.Device{{ID: "box-a", Name: "Alpha", Online: true, Reachable: true}},
		sessions: map[string][]proto.Session{
			"box-a": {
				// Even if the node reports a newer row, read-only resolution must never mutate or auto-restore the archive.
				{
					MachineID: "box-a",
					SessionID: "agy-99887766-1111-2222-3333-444444444444",
					Title:     "Kept archived",
					State:     proto.StateIdle,
					UpdatedAt: now,
				},
			},
		},
	}
	dom := references.New(references.Dependencies{
		Store:  func() references.Store { return store },
		Source: src,
		Clock:  fakeClock{now: now},
	})
	resp, err := dom.Resolve(ctx, assistantwire.ReferencesResolveRequest{
		Items: []assistantwire.ReferenceQuery{
			{Kind: assistantwire.ReferenceKindDecision, Raw: "odc_a1b2c3d4e5f6"},
			{Kind: assistantwire.ReferenceKindDecision, Raw: "odc_112233445566"},
			{Kind: assistantwire.ReferenceKindPlan, Raw: "plan_aabbccddeeff"},
			{Kind: assistantwire.ReferenceKindAgent, Raw: "agy-99887766"},
		},
	})
	if err != nil {
		t.Fatalf("Resolve error: %v", err)
	}
	if r := resp.Results[0]; r.Status != assistantwire.ReferenceStatusUnique || r.Match == nil || r.Match.Title != "Approve canary release" || r.Match.Status != "completed" || r.Match.TodoID != "todo_1111222233334444" {
		t.Fatalf("historical decision result = %+v", r)
	}
	if r := resp.Results[1]; r.Status != assistantwire.ReferenceStatusUnique || r.Match == nil || r.Match.Status != "pending" {
		t.Fatalf("expired snooze decision result = %+v", r)
	}
	if r := resp.Results[2]; r.Status != assistantwire.ReferenceStatusUnique || r.Match == nil || r.Match.ConversationID != "conv-main" || len(r.Match.TodoIDs) != 2 {
		t.Fatalf("plan result = %+v", r)
	}
	if r := resp.Results[3]; r.Status != assistantwire.ReferenceStatusUnique || r.Match == nil || !r.Match.Archived {
		t.Fatalf("archived agent result = %+v", r)
	}

	after, ok, err := store.SessionArchive(ctx, "box-a", "agy-99887766-1111-2222-3333-444444444444")
	if err != nil || !ok || !after.Archived {
		t.Fatalf("archive row mutated or restored: ok=%v err=%v after=%+v", ok, err, after)
	}
}
