package selfsettings

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type fakeFleet struct {
	machines []Machine
	renamed  []string
	moved    []string
}

func (f *fakeFleet) fleet() Fleet {
	return Fleet{
		Machines: func() []Machine { return f.machines },
		Managers: func(context.Context) ([]Manager, error) {
			return []Manager{{ID: "assistant", Name: "Built-in", Online: true}, {ID: "m-0b0b0b", Name: "Second"}}, nil
		},
		Rename: func(_ context.Context, id, name string) (string, error) {
			if strings.Contains(name, "\n") {
				return "", errors.New("invalid name")
			}
			f.renamed = append(f.renamed, id+"="+name)
			return name, nil
		},
		Move: func(_ context.Context, id, to string) error {
			f.moved = append(f.moved, id+"→"+to)
			return nil
		},
	}
}

func set(t *testing.T, s Setting, value string) (*Change, error) {
	t.Helper()
	return s.Set(context.Background(), json.RawMessage(value))
}

func TestMachineNameIsCheckedThenRenamed(t *testing.T) {
	t.Parallel()
	f := &fakeFleet{machines: []Machine{{ID: "box", Name: "Box", Manager: "assistant"}, {ID: "mac", Name: "mac", Manager: "m-0b0b0b"}}}
	s := f.fleet().Name(i18n.En)
	if s.Risk != RiskNormal || !json.Valid(s.Schema) || s.Applies == "" {
		t.Fatalf("describe: %+v", s)
	}
	if out, err := s.Get(context.Background()); err != nil || out != "- box: Box\n- mac: mac" {
		t.Fatalf("get: %q %v", out, err)
	}
	for _, bad := range []string{`{"machine_id":"nope","name":"x"}`, `{"machine_id":"box"}`, `{"machine_id":"box","name":"x","icon":"server"}`, `"box"`} {
		if _, err := set(t, s, bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if c, err := set(t, s, `{"machine_id":"mac","name":""}`); err != nil || c.Apply != nil || c.Summary != "mac: no change" {
		t.Fatalf("its id again, which it is: %+v %v", c, err)
	}
	c, err := set(t, s, `{"machine_id":"box","name":" Studio "}`)
	if err != nil || c.Confirm || c.Summary != "Rename the computer Box → Studio" {
		t.Fatalf("rename: %+v %v", c, err)
	}
	if out, err := c.Apply(context.Background(), nil); err != nil || out != "The computer box is now named Studio." || f.renamed[0] != "box=Studio" {
		t.Fatalf("applied: %q %v %v", out, err, f.renamed)
	}
	c, _ = set(t, s, `{"machine_id":"box","name":"two\nlines"}`)
	if _, err := c.Apply(context.Background(), nil); err == nil || len(f.renamed) != 1 {
		t.Fatalf("a name the hub refuses: %v %v", err, f.renamed)
	}
}

func TestMachineManagerWaitsForTheCard(t *testing.T) {
	t.Parallel()
	f := &fakeFleet{machines: []Machine{{ID: "box", Name: "Box", Manager: "assistant"}, {ID: "odd", Name: "Odd"}}}
	s := f.fleet().Manager(i18n.En)
	if s.Risk != RiskSensitive || !json.Valid(s.Schema) {
		t.Fatalf("describe: %+v", s)
	}
	if out, err := s.Get(context.Background()); err != nil || !strings.Contains(out, "- box (Box): manager assistant") ||
		!strings.Contains(out, "- m-0b0b0b (Second), offline") || !strings.Contains(out, "- odd (Odd): manager not known") {
		t.Fatalf("get: %q %v", out, err)
	}
	for _, bad := range []string{`{"machine_id":"box","manager_id":"m-nope"}`, `{"machine_id":"nope","manager_id":"m-0b0b0b"}`,
		`{"machine_id":"box"}`, `{"machine_id":"box","manager_id":"m-0b0b0b","now":true}`, `{"machine_id":"odd","manager_id":"m-0b0b0b"}`} {
		if _, err := set(t, s, bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if c, err := set(t, s, `{"machine_id":"box","manager_id":"assistant"}`); err != nil || c.Apply != nil {
		t.Fatalf("where it is: %+v %v", c, err)
	}
	c, err := set(t, s, `{"machine_id":"box","manager_id":"m-0b0b0b"}`)
	if err != nil || !c.Confirm || c.Summary != "Move the computer Box from Built-in to Second" || len(f.moved) != 0 {
		t.Fatalf("move: %+v %v %v", c, err, f.moved)
	}
	if out, err := c.Apply(context.Background(), nil); err != nil || !strings.Contains(out, "now carried by Second (m-0b0b0b)") || f.moved[0] != "box→m-0b0b0b" {
		t.Fatalf("applied: %q %v %v", out, err, f.moved)
	}
}

func TestValueSettingRefusesBeforeApplying(t *testing.T) {
	t.Parallel()
	now, puts := "release", 0
	s := Value{Key: "hub.update_channel", Enum: []string{"release", "beta"},
		Get: func(context.Context) (string, error) { return now, nil },
		Put: func(_ context.Context, v string) error { now, puts = v, puts+1; return nil }}.Setting(i18n.En)
	if s.Title != "Hub update channel" || s.Value != "release or beta" {
		t.Fatalf("entry: %+v", s)
	}
	if _, err := set(t, s, `"nightly"`); err == nil {
		t.Fatal("a word it does not take")
	}
	if c, err := set(t, s, `"release"`); err != nil || c.Apply != nil {
		t.Fatalf("the value in effect: %+v %v", c, err)
	}
	c, err := set(t, s, `"beta"`)
	if err != nil || puts != 0 {
		t.Fatalf("set: %v, %d puts", err, puts)
	}
	if out, err := c.Apply(context.Background(), nil); err != nil || out != "hub.update_channel is now beta." || now != "beta" ||
		c.Summary != "Change Hub update channel: release → beta" || s.Saved(t.Context(), "release", c, out) != "hub.update_channel: release → beta\nhub.update_channel is now beta." {
		t.Fatalf("applied: %q %v (%s)", out, err, s.Saved(t.Context(), "release", c, out))
	}
}
