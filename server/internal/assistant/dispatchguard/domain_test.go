package dispatchguard

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type stubStore struct {
	ok  bool
	pol Policy
	err error
}

func (s *stubStore) Setting(_ context.Context, key string, out any) (bool, error) {
	if key != SettingKey {
		return false, nil
	}
	if s.err != nil {
		return false, s.err
	}
	if !s.ok {
		return false, nil
	}
	*(out.(*Policy)) = s.pol.Clone()
	return true, nil
}

func TestZeroDependenciesAllowsDispatch(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	if err := d.Refusal(t.Context(), "box", "s1", "task_plan"); err != nil {
		t.Fatalf("zero deps refused: %v", err)
	}
	tools := []proto.Tool{{Name: "task_plan"}, {Name: "notify_user"}}
	if got := d.FilterTools(t.Context(), "box", "s1", tools); len(got) != 2 {
		t.Fatalf("zero deps filtered tools: %+v", got)
	}
}

func TestClockExpiryAndCaptureConsistency(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	exp := now.Add(time.Minute)
	st := &stubStore{
		ok: true,
		pol: Policy{
			Enabled:   true,
			ExpiresAt: &exp,
			Targets:   []Target{{MachineID: "box", SessionID: "s1", Deny: []string{"task_plan"}}},
		},
	}
	cur := now
	d := New(Dependencies{
		Store: func() Store { return st },
		Clock: func() time.Time { return cur },
	})

	ctx, _ := WithCapture(t.Context())
	filtered := d.FilterTools(ctx, "box", "s1", []proto.Tool{{Name: "task_plan"}, {Name: "notify_user"}})
	if len(filtered) != 1 || filtered[0].Name != "notify_user" {
		t.Fatalf("filtered = %+v", filtered)
	}
	// Advancing clock after capture must keep the same discovery cursor for the sampled capture.
	cur = exp.Add(time.Second)
	if cursor := d.DiscoveryCursor(ctx, "box", "s1", true, "rev1"); cursor != "rev1:guard=task_plan" {
		t.Fatalf("captured cursor = %q", cursor)
	}
	// A fresh context sees the expired policy.
	if err := d.Refusal(t.Context(), "box", "s1", "task_plan"); err != nil {
		t.Fatalf("expired guard refused: %v", err)
	}
}

func TestStoreErrorFailsClosed(t *testing.T) {
	t.Parallel()
	st := &stubStore{err: errors.New("boom")}
	d := New(Dependencies{Store: func() Store { return st }})
	if err := d.Refusal(t.Context(), "box", "s1", "task_plan"); err == nil {
		t.Fatal("expected fail-closed refusal on store error")
	}
}
