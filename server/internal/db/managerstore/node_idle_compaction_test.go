package managerstore

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestNodeIdleCompactionStateRoundTrip(t *testing.T) {
	d, ctx := open(t), context.Background()
	for _, tc := range []struct {
		name     string
		raw      string
		awaiting bool
	}{
		{"older_node", "", false},
		{"attempted", `{"policy":{"enabled":true,"idle_minutes":30,"context_tokens":300000},"since":"2026-01-02T03:04:05Z","tokens":450000,"attempted":true,"future":{"keep":true}}`, true},
		{"rearmed", `{"policy":{"enabled":false,"idle_minutes":45,"context_tokens":600000},"since":"2026-01-02T04:05:06Z","tokens":90000,"attempted":false}`, false},
		{"cleared", "", true},
		{"null", "null", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := map[string]any{"launcher": "claude", "cwd": "/example/main"}
			if tc.awaiting {
				wire["awaiting_first_message"] = true
			}
			if tc.raw != "" {
				wire["idle_compaction"] = json.RawMessage(tc.raw)
			}
			raw, err := json.Marshal(wire)
			if err != nil {
				t.Fatal(err)
			}
			var state NodeSession
			if err := json.Unmarshal(raw, &state); err != nil {
				t.Fatal(err)
			}
			if err := d.PutNodeSession(ctx, "example-machine", "example-main", state); err != nil {
				t.Fatal(err)
			}
			var model json.RawMessage
			if err := d.QueryRow(ctx, `SELECT value FROM settings WHERE key = 'node_model.example-machine.example-main'`).Scan(&model); err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(model, &fields); err != nil {
				t.Fatal(err)
			}
			var want, stored any
			if tc.raw != "" {
				if err := json.Unmarshal([]byte(tc.raw), &want); err != nil {
					t.Fatal(err)
				}
			}
			if len(fields["idle_compaction"]) > 0 {
				if err := json.Unmarshal(fields["idle_compaction"], &stored); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(stored, want) {
				t.Fatalf("stored idle compaction = %s, want %s", fields["idle_compaction"], tc.raw)
			}
			var awaiting bool
			if err := json.Unmarshal(fields["awaiting_first_message"], &awaiting); err != nil {
				t.Fatal(err)
			}
			if awaiting != tc.awaiting {
				t.Fatalf("stored awaiting first message = %v, want %v", awaiting, tc.awaiting)
			}
			sessions, err := d.NodeSessions(ctx, "example-machine")
			if err != nil {
				t.Fatal(err)
			}
			if got := sessions["example-main"].AwaitingFirstMessage; got != tc.awaiting {
				t.Fatalf("loaded awaiting first message = %v, want %v", got, tc.awaiting)
			}
			raw, err = json.Marshal(sessions["example-main"])
			if err != nil {
				t.Fatal(err)
			}
			fields = nil
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			var loaded any
			if len(fields["idle_compaction"]) > 0 {
				if err := json.Unmarshal(fields["idle_compaction"], &loaded); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(loaded, want) {
				t.Fatalf("loaded idle compaction = %s, want %s", fields["idle_compaction"], tc.raw)
			}
			if want == nil && len(fields["idle_compaction"]) > 0 {
				t.Fatal("absent idle compaction must remain omitted on state.load")
			}
		})
	}
}

func TestNodeCheckpointRecoveryStateRoundTrip(t *testing.T) {
	d, ctx := open(t), context.Background()
	want := NodeSession{
		Launcher:            "agy",
		Cwd:                 "/example/main",
		AgyCheckpoint:       42,
		RecoveryPending:     "00000000-0000-4000-8000-000000000042",
		RecoveryHookPending: true,
	}
	if err := d.PutNodeSession(ctx, "example-machine", "agy-main", want); err != nil {
		t.Fatal(err)
	}
	sessions, err := d.NodeSessions(ctx, "example-machine")
	if err != nil {
		t.Fatal(err)
	}
	got := sessions["agy-main"]
	if got.AgyCheckpoint != want.AgyCheckpoint || got.RecoveryPending != want.RecoveryPending || got.RecoveryHookPending != want.RecoveryHookPending {
		t.Fatalf("loaded checkpoint recovery state = %+v, want %+v", got, want)
	}
	// Clearing recovery keeps AgyCheckpoint so the same CHECKPOINT does not re-trigger after restart.
	want.RecoveryPending = ""
	want.RecoveryHookPending = false
	if err := d.PutNodeSession(ctx, "example-machine", "agy-main", want); err != nil {
		t.Fatal(err)
	}
	sessions, err = d.NodeSessions(ctx, "example-machine")
	if err != nil {
		t.Fatal(err)
	}
	got = sessions["agy-main"]
	if got.AgyCheckpoint != 42 || got.RecoveryPending != "" || got.RecoveryHookPending {
		t.Fatalf("after clear = %+v, want AgyCheckpoint=42 with empty recovery flags", got)
	}
}
