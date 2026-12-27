package agentsdisplay

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

type memStore map[string]json.RawMessage

func (m memStore) Setting(_ context.Context, key string, out any) (bool, error) {
	raw, ok := m[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (m memStore) PutSetting(_ context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	m[key] = raw
	return err
}

func TestHerdrTabPreference(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := memStore{}
	d := New(func() any { return st })
	if got, err := d.Read(ctx); err != nil || got.UseHerdrTabName {
		t.Fatalf("defaults: %+v %v", got, err)
	}

	if _, err := d.Put(ctx, assistantwire.AgentsDisplayPut{}); !errors.Is(err, ErrInvalid) || len(st) != 0 {
		t.Fatalf("missing preference: %v, stored %v", err, st)
	}
	for _, on := range []bool{true, false} {
		if got, err := d.Put(ctx, assistantwire.AgentsDisplayPut{UseHerdrTabName: &on}); err != nil || got.UseHerdrTabName != on {
			t.Fatalf("herdr name: %+v %v", got, err)
		}
	}
	off := false
	none := New(func() any { return nil })
	if _, err := none.Read(ctx); err == nil {
		t.Fatal("read without a store")
	}
	if _, err := none.Put(ctx, assistantwire.AgentsDisplayPut{UseHerdrTabName: &off}); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("put without a store: %v", err)
	}
}
