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

// A put changes one choice and leaves the other; a put the route refuses changes nothing; no store is no store.
func TestPutChangesOneChoice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := memStore{}
	d := New(func() any { return st })
	if got, err := d.Read(ctx); err != nil || !got.ShowBotmux || got.Configured || got.UseHerdrTabName {
		t.Fatalf("defaults: %+v %v", got, err)
	}
	on, off := true, false
	for _, bad := range []assistantwire.AgentsDisplayPut{{}, {ShowBotmux: &off, UseHerdrTabName: &on}, {UseHerdrTabName: &on, OnlyIfUnset: true}} {
		if _, err := d.Put(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if len(st) != 0 {
		t.Fatalf("a refused put saved %v", st)
	}
	if _, err := d.Put(ctx, assistantwire.AgentsDisplayPut{ShowBotmux: &on, OnlyIfUnset: true}); err == nil {
		t.Fatal("only_if_unset without an atomic store")
	}
	if got, err := d.Put(ctx, assistantwire.AgentsDisplayPut{UseHerdrTabName: &on}); err != nil || !got.UseHerdrTabName || !got.ShowBotmux || got.Configured {
		t.Fatalf("herdr name: %+v %v", got, err)
	}
	if got, err := d.Put(ctx, assistantwire.AgentsDisplayPut{ShowBotmux: &off}); err != nil || got.ShowBotmux || !got.Configured || !got.UseHerdrTabName {
		t.Fatalf("botmux: %+v %v", got, err)
	}
	none := New(func() any { return nil })
	if _, err := none.Read(ctx); err == nil {
		t.Fatal("read without a store")
	}
	if _, err := none.Put(ctx, assistantwire.AgentsDisplayPut{ShowBotmux: &off}); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("put without a store: %v", err)
	}
}
