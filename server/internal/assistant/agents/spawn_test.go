package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSpawnContractPersistsAndReachesThePeer(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	args := map[string]any{"prompt": "Review the build.", "scope": "Read only the build scripts.", "deliverable": "Send the failing step.", "max_turns": 1, "fanout_limit": 5}
	out := a2aCreateOK(t, s, h, st, from, args)
	rows, err := st.A2AStarts(t.Context(), from.Owner, time.Time{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("launch records = %v, %v", rows, err)
	}
	m, err := decodeMessage(&rows[0], nil)
	want := SpawnContract{Scope: "Read only the build scripts.", Deliverable: "Send the failing step.", MaxTurns: 1}
	if err != nil || m.Start.SpawnContract != want || m.Start.FanoutLimit != 5 {
		t.Fatalf("stored contract = %+v, %v", m, err)
	}
	prompt := h.started()[0]["prompt"].(string)
	for _, phrase := range []string{want.Scope, want.Deliverable, "managed input turn limit is 1", "Review the build."} {
		if !strings.Contains(prompt, phrase) {
			t.Errorf("opening prompt omits %q: %s", phrase, prompt)
		}
	}
	res, failed := a2aTool(t, s, from.Ref, "a2a_create", args)
	var retry a2aCreated
	if failed || json.Unmarshal([]byte(res), &retry) != nil || retry != out {
		t.Fatalf("retried launch = %s", res)
	}
	if _, err := h.domain(t, st).AdmitSpawnTurn(t.Context(), out.Ref, "follow-up"); !errors.Is(err, ErrSpawnBudgetExhausted) {
		t.Fatalf("one-turn launch admitted a follow-up after reopening the domain: %v", err)
	}
	args["scope"] = "Read only the dependency manifest."
	if other := a2aCreateOK(t, s, h, st, from, args); other.Ref == out.Ref {
		t.Fatalf("a changed contract reused the old launch: %+v", other)
	}
}

func TestSpawnTurnReservationSettlesByInputIdentity(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	out := a2aCreateOK(t, s, h, st, from, map[string]any{"prompt": "Review the parser.", "max_turns": 2})
	reserve := func(input string) func(bool) {
		t.Helper()
		finish, err := s.AdmitSpawnTurn(t.Context(), out.Ref, input)
		if err != nil || finish == nil {
			t.Fatalf("reserve %q: finish=%t, error=%v", input, finish != nil, err)
		}
		return finish
	}
	reserve("refused")(false)
	first, second := reserve("same-input"), reserve("same-input")
	first(false)
	if _, err := s.AdmitSpawnTurn(t.Context(), out.Ref, "other-input"); !errors.Is(err, ErrSpawnBudgetExhausted) {
		t.Fatalf("a pending retry lost its reservation: %v", err)
	}
	second(true)
	if finish, err := h.domain(t, st).AdmitSpawnTurn(t.Context(), out.Ref, "same-input"); err != nil || finish != nil {
		t.Fatalf("durable input retry: finish=%t, error=%v", finish != nil, err)
	}
	if _, err := s.AdmitSpawnTurn(t.Context(), out.Ref, "new-input"); !errors.Is(err, ErrSpawnBudgetExhausted) {
		t.Fatalf("a distinct input was admitted after the budget was used: %v", err)
	}
}

func TestSpawnRejectsInvalidOptionalFields(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	for field, value := range map[string]any{"scope": strings.Repeat("x", maxSpawnText+1), "deliverable": "\u0000", "max_turns": 0, "fanout_limit": maxSpawnFanout + 1} {
		result, failed := a2aTool(t, s, from.Ref, "a2a_create", map[string]any{"prompt": "Review the parser.", field: value})
		if !failed || !strings.Contains(result, field) {
			t.Errorf("%s was admitted: %s", field, result)
		}
	}
	if len(h.started()) != 0 {
		t.Fatal("an invalid request reached the node")
	}
}

func TestPendingSpawnReservationsShareOnlyTheirParentTasksFanout(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, warm := a2aFixture(t)
	ctx := t.Context()
	const task = "todo_first"
	var ready *message
	for i := range DefaultSpawnFanout {
		child := Ref{Machine: "box", Session: fmt.Sprintf("child-%d", i)}
		if i == 0 {
			child = warm
		}
		m, err := s.a2aStore(ctx, st, from, child, "Review the build.", &Start{ParentTask: task, Pending: true}, fmt.Sprint(i))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			ready = m
		}
	}
	colleague := Ref{Machine: "mac", Session: "second-caller"}
	check := func(parent string, limit int) error {
		return s.CheckSpawnCapacity(ctx, colleague, parent, limit, h.clock.Now())
	}
	if err := check(task, DefaultSpawnFanout); err == nil {
		t.Fatal("a different caller could exceed the task's pending capacity")
	}
	if err := check(task, DefaultSpawnFanout+1); err != nil {
		t.Fatalf("the requested extra slot was refused: %v", err)
	}
	if err := check("todo_second", DefaultSpawnFanout); err != nil {
		t.Fatalf("a different task shared the first task's capacity: %v", err)
	}
	ready.State, ready.Start.Pending = a2aDelivered, false
	if err := s.save(ctx, st, ready, 0); err != nil {
		t.Fatal(err)
	}
	if err := check(task, DefaultSpawnFanout); err != nil {
		t.Fatalf("a warm idle child still occupied a slot: %v", err)
	}
	h.setSession(warm.Machine, warm.Session, func(row *proto.Session) { row.Status = proto.StatusBlocked })
	if err := check(task, DefaultSpawnFanout); err == nil {
		t.Fatal("a blocked child released its slot")
	}
}
