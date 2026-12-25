package models

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type profileTestStore map[string]json.RawMessage

func (s profileTestStore) Setting(_ context.Context, key string, into any) (bool, error) {
	raw, ok := s[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, into)
}

func (s profileTestStore) PutSetting(_ context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	if err == nil {
		s[key] = raw
	}
	return err
}

func TestSeedProfileUsesClockAndKeepsNewestHistory(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	d := New(Dependencies{Now: func() time.Time { return now }})
	var state ProfileState
	d.SeedProfile(&state)
	d.SeedProfile(&state)
	if state.Active != "performance" || !state.At.Equal(now) || len(state.Events) != 1 || state.Events[0].Action != "seed" {
		t.Fatalf("seeded state %+v", state)
	}
	for i := 1; i <= maxProfileEvents; i++ {
		state.Record(ModelProfileEvent{At: now.Add(time.Duration(i) * time.Second), Action: "save"})
	}
	if len(state.Events) != maxProfileEvents || !state.Events[0].At.Equal(now.Add(time.Second)) ||
		!state.Events[maxProfileEvents-1].At.Equal(now.Add(maxProfileEvents*time.Second)) {
		t.Fatalf("retained events %+v", state.Events)
	}
}
