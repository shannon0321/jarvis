package agents

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSpawnContractPersistsAndReachesThePeer(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	args := map[string]any{"prompt": "Review the build.", "scope": "Read only the build scripts.", "deliverable": "Send the failing step."}
	out := a2aCreateOK(t, s, h, st, from, args)
	rows, err := st.A2AStarts(t.Context(), from.Owner, time.Time{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("launch records = %v, %v", rows, err)
	}
	m, err := decodeMessage(&rows[0], nil)
	want := SpawnContract{Scope: "Read only the build scripts.", Deliverable: "Send the failing step."}
	if err != nil || m.Start.SpawnContract != want {
		t.Fatalf("stored contract = %+v, %v", m, err)
	}
	prompt := h.started()[0]["prompt"].(string)
	for _, phrase := range []string{want.Scope, want.Deliverable, "Review the build."} {
		if !strings.Contains(prompt, phrase) {
			t.Errorf("opening prompt omits %q: %s", phrase, prompt)
		}
	}
	res, failed := a2aTool(t, s, from.Ref, "a2a_create", args)
	var retry a2aCreated
	if failed || json.Unmarshal([]byte(res), &retry) != nil || retry != out {
		t.Fatalf("retried launch = %s", res)
	}
	args["max_turns"], args["fanout_limit"] = 2, 5 // stale schemas must replay the same launch
	if res, failed = a2aTool(t, s, from.Ref, "a2a_create", args); failed || json.Unmarshal([]byte(res), &retry) != nil || retry != out {
		t.Fatalf("legacy arguments changed the launch: %s", res)
	}
	args["scope"] = "Read only the dependency manifest."
	if other := a2aCreateOK(t, s, h, st, from, args); other.Ref == out.Ref {
		t.Fatalf("a changed contract reused the old launch: %+v", other)
	}
}

func TestSpawnRejectsInvalidOptionalFields(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	for field, value := range map[string]any{"scope": strings.Repeat("x", maxSpawnText+1), "deliverable": "\u0000"} {
		result, failed := a2aTool(t, s, from.Ref, "a2a_create", map[string]any{"prompt": "Review the parser.", field: value})
		if !failed || !strings.Contains(result, field) {
			t.Errorf("%s was admitted: %s", field, result)
		}
	}
	if len(h.started()) != 0 {
		t.Fatal("an invalid request reached the node")
	}
}

func TestPendingPeersDoNotBlockLaunchOrDuplicateItsReceipt(t *testing.T) {
	t.Parallel()
	s, _, st, cfg, from, _ := a2aFixture(t)
	const count = 6
	var calls sync.WaitGroup
	var ids [count][2]string
	for i := range count {
		raw := []byte(fmt.Sprintf(`{"prompt":"Review file %d."}`, i))
		for j := range 2 {
			calls.Go(func() {
				m, err := s.a2aCreate(t.Context(), st, cfg, from, raw)
				if err != nil {
					t.Error(err)
					return
				}
				ids[i][j] = m.ID
			})
		}
	}
	calls.Wait()
	for i, pair := range ids {
		if pair[0] == "" || pair[0] != pair[1] {
			t.Errorf("launch %d receipts = %v", i, pair)
		}
	}
	rows, err := st.A2AStarts(t.Context(), from.Owner, time.Time{})
	if err != nil || len(rows) != count {
		t.Fatalf("pending peer launches = %d, want %d, err = %v", len(rows), count, err)
	}
	t.Logf("peer launches accepted: %d/%d", len(rows), count)
}
