package assistantwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/jsonsubset"
)

// The shared to-do fixtures round-trip through the generated types and satisfy the schema.
func TestTodoViewSamplesRoundTrip(t *testing.T) {
	root := todoViewSchema(t)
	samples := todoViewSamples(t)
	seen := map[string]bool{}
	for _, s := range samples {
		v := todoViewDefs[s.def]()
		d := json.NewDecoder(bytes.NewReader(s.raw))
		d.DisallowUnknownFields()
		if err := d.Decode(v); err != nil {
			t.Fatalf("%s: %v", s.where, err)
		}
		out, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: %v", s.where, err)
		}
		var want, got any
		if err := json.Unmarshal(s.raw, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s: written back differently\n want %s\n got  %s", s.where, s.raw, out)
		}
		if p := checkTodoView(t, root, s.def, out); p != "" {
			t.Errorf("%s: %s", s.where, p)
		}
		seen[s.def] = true
	}
	for _, def := range []string{"TodoSummary", "TodoCounts", "TodoTimeline", "TodoResult", "TodoRecap",
		"TodoItemDetail", "TodoDecidePush", "TodoSupervisionLog"} {
		if !seen[def] {
			t.Errorf("no %s sample", def)
		}
	}
}

// The schema requires a sections map with each section present.
func TestTodoViewNilListsAreCaught(t *testing.T) {
	root := todoViewSchema(t)
	for _, c := range []struct {
		def  string
		v    any
		want string
	}{
		{"TodoCounts", TodoCounts{}, "$.sections: should be object, is null"},

		{"TodoCounts", TodoCounts{Sections: map[string]int{"needs_you": 0}}, `$.sections: missing required "can_wait"`},
	} {
		out, err := json.Marshal(c.v)
		if err != nil {
			t.Fatal(err)
		}
		if p := checkTodoView(t, root, c.def, out); p != c.want {
			t.Errorf("%s %s: %q, want %q", c.def, out, p, c.want)
		}
	}
}

// checkTodoView says what in raw does not hold to the schema's definition def, "" when it all does. The projection's
// and the hub's tests can make the same check with internal/jsonsubset.
func checkTodoView(t *testing.T, root map[string]any, def string, raw []byte) string {
	t.Helper()
	v, err := jsonsubset.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	schema, _ := root["$defs"].(map[string]any)[def].(map[string]any)
	if schema == nil {
		t.Fatalf("no definition %s", def)
	}
	return jsonsubset.ValidateAt(root, schema, v, "$", 0)
}

type todoViewSample struct {
	def, where string
	raw        json.RawMessage
}

// todoViewSamples are the expected values of every todo-view, todo-counts, todo-rounds, todo-push and supervision-log
// case, what the item route carries of each todo-rounds and supervision-log case, with the definition each holds to.
func todoViewSamples(t *testing.T) []todoViewSample {
	t.Helper()
	var out []todoViewSample
	for _, domain := range []string{"todo-view", "todo-counts", "todo-rounds", "todo-push", "supervision-log"} {
		files, err := filepath.Glob(filepath.Join("..", "..", "..", "spec", "fixtures", domain, "*.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("spec/fixtures/%s: %v", domain, err)
		}
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Cases []struct {
					Name string

					Expected struct {
						View   json.RawMessage `json:"view"`
						Counts json.RawMessage `json:"counts"`

						Timeline json.RawMessage   `json:"timeline"`
						Results  []json.RawMessage `json:"results"`
						Recap    json.RawMessage   `json:"recap"`
						Latest   []string          `json:"latest"`
						Todo     json.RawMessage   `json:"todo"`

						Supervision json.RawMessage `json:"supervision"`
					}
				}
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			for _, c := range doc.Cases {
				where := fmt.Sprintf("%s/%s %s", domain, filepath.Base(f), c.Name)
				for def, raw := range map[string]json.RawMessage{"TodoSummary": c.Expected.View,
					"TodoCounts":   c.Expected.Counts,
					"TodoTimeline": c.Expected.Timeline, "TodoRecap": c.Expected.Recap,
					"TodoDecidePush": c.Expected.Todo, "TodoSupervisionLog": c.Expected.Supervision} {
					if raw != nil {
						out = append(out, todoViewSample{def: def, where: where + " " + def, raw: raw})
					}
				}
				if raw := c.Expected.Supervision; raw != nil {
					out = append(out, todoViewSample{def: "TodoItemDetail", where: where + " TodoItemDetail",
						raw: json.RawMessage(`{"supervision":` + string(raw) + `}`)})
				}
				for i, raw := range c.Expected.Results {
					out = append(out, todoViewSample{def: "TodoResult", where: fmt.Sprintf("%s TodoResult %d", where, i),
						raw: raw})
				}
				if c.Expected.Timeline != nil {
					out = append(out, todoViewSample{def: "TodoItemDetail", where: where + " TodoItemDetail",
						raw: itemDetailSample(t, c.Expected.Timeline, c.Expected.Latest, c.Expected.Recap, c.Expected.Results)})
				}
			}
		}
	}
	return out
}

// itemDetailSample is what GET /api/v1/todos/{id} carries beside the row for a todo-rounds case (TodoItemDetail,
// #10465): the rounds of its timeline the paper shows (the case's latest), how many it has, its recap and results.
func itemDetailSample(t *testing.T, timeline json.RawMessage, latest []string, recap json.RawMessage, results []json.RawMessage) json.RawMessage {
	t.Helper()
	var tl struct {
		Rounds []json.RawMessage `json:"rounds"`
	}
	if err := json.Unmarshal(timeline, &tl); err != nil {
		t.Fatal(err)
	}
	shown := []json.RawMessage{}
	for _, r := range tl.Rounds {
		var head struct{ ID string }
		if err := json.Unmarshal(r, &head); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(latest, head.ID) {
			shown = append(shown, r)
		}
	}
	detail := map[string]any{"rounds": shown, "rounds_total": len(tl.Rounds)}
	if recap != nil {
		detail["recap"] = recap
	}
	if len(results) > 0 {
		detail["results"] = results
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// todoViewSchema is schema/wire/todo-view.schema.json, compiled for jsonsubset.
func todoViewSchema(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "schema", "wire", "todo-view.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := jsonsubset.Compile(data)
	if err != nil {
		t.Fatal(err)
	}
	return root
}
