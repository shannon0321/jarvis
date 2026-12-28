package ownerfence

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestInteractionAnswersResolveOnlyUnambiguousKeys(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a, \"b\" ", 90)
	options := []proto.QuestionOption{{Label: "A"}, {Label: "B"}}
	ix := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{
		{Question: long, Header: "Target", Options: options},
		{Question: "Which?", Header: "Scope", MultiSelect: true, Options: options},
	}}
	want := map[string]string{long: "A", "Which?": "A, B"}
	for _, keys := range [][2]string{{long, "Which?"}, {"Target", "Scope"}, {"1", "#2"}, {"#1", "2"}} {
		raw, _ := json.Marshal(map[string]any{keys[0]: "A", keys[1]: []string{"A", "B"}})
		if got, err := InteractionAnswers(ix, raw); err != nil || !maps.Equal(got, want) {
			t.Errorf("answers = %v, %v", got, err)
		}
	}
	refuse := func(raw, reason string) {
		t.Helper()
		if _, err := InteractionAnswers(ix, []byte(raw)); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %v, want %s", raw, err, reason)
		}
	}
	refuse(`{"1":"A","#1":"B","2":"A"}`, "multiple")
	// What a peer wrote is marked as such: its questions in quotes, its options in brackets.
	refuse(`{"0":"A"}`, "not a question this interaction asks; it asks: "+strconv.Quote(long)+`; "Which?"`)
	refuse(`{"1":"C","2":"A"}`, `options ("A", "B")`)
	refuse(`{"1":["A","B"],"2":"A"}`, `takes one option (options: "A", "B")`)
	ix.Questions[1].Header = "Target"
	refuse(`{"Target":"A"}`, "ambiguous")
	ix.Questions[1].Header = "1"
	refuse(`{"1":"A"}`, "ambiguous")
	ix.Questions[1].Question = "1"
	if got, err := InteractionAnswers(ix, []byte(`{"#1":"A","1":"B"}`)); err != nil || got["1"] != "B" {
		t.Errorf("exact numeric question: %v %v", got, err)
	}
	ix.Secret = true
	refuse(`{"#1":"A","1":"B"}`, "only the owner")
}

func TestInteractionAnswersAcceptJSONQuotedQuestionKeys(t *testing.T) {
	t.Parallel()
	question := "指定键有54字符，需要缩短吗？"
	options := []proto.QuestionOption{{Label: "批准缩短键 (Recommended)"}}
	ix := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{
		{Question: question, Header: "Target", Options: options},
	}}
	for _, bare := range []string{"1", "#1", question, "Target"} {
		key := bare
		for depth := range 3 {
			for _, input := range []string{key, " \t" + key + "\n "} {
				raw, _ := json.Marshal(map[string]string{input: options[0].Label})
				got, err := InteractionAnswers(ix, raw)
				if err != nil || got[question] != options[0].Label || len(got) != 1 {
					t.Errorf("key=%q depth=%d: %v (%v)", input, depth, got, err)
				}
			}
			encoded, _ := json.Marshal(key)
			key = string(encoded)
		}
	}
}

func TestInteractionAnswersQuotedKeysKeepQuestionIdentity(t *testing.T) {
	t.Parallel()
	options := []proto.QuestionOption{{Label: "A"}, {Label: "B"}}
	ix := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{
		{Question: "First?", Header: "Target", Options: options},
		{Question: "Second?", Header: "Scope", Options: options},
	}}
	check := func(input map[string]string, want map[string]string, reason string) {
		t.Helper()
		raw, _ := json.Marshal(input)
		got, err := InteractionAnswers(ix, raw)
		if reason != "" {
			if err == nil || got != nil || !strings.Contains(err.Error(), reason) {
				t.Errorf("%s: got %v (%v), want refusal %q", raw, got, err, reason)
			}
		} else if err != nil || !maps.Equal(got, want) {
			t.Errorf("%s: got %v (%v), want %v", raw, got, err, want)
		}
	}
	check(map[string]string{`"#1"`: "A", `"2"`: "B"}, map[string]string{"First?": "A", "Second?": "B"}, "")
	check(map[string]string{`"1"`: "A"}, nil, "every question")
	check(map[string]string{"1": "A", `"#1"`: "B", "2": "B"}, nil, "multiple answers")
	check(map[string]string{`"0"`: "A", "2": "B"}, nil, "not a question")
	check(map[string]string{`"3"`: "A", "2": "B"}, nil, "not a question")
	check(map[string]string{`"1`: "A", "2": "B"}, nil, "not a question")
	ix.Questions[1].Header = "Target"
	check(map[string]string{`"Target"`: "A", "2": "B"}, nil, "ambiguous")
	ix.Questions[1].Header = "1"
	check(map[string]string{`"1"`: "A", "2": "B"}, nil, "ambiguous")
	ix.Questions[1].Question = `"1"`
	check(map[string]string{"#1": "A", `"1"`: "B"}, map[string]string{"First?": "A", `"1"`: "B"}, "")
	ix.Questions[1].Question = "First?"
	check(map[string]string{`"#1"`: "A", "2": "B"}, nil, "ambiguous")
	ix.Questions = ix.Questions[:1]
	check(map[string]string{"qty": "A"}, nil, "not a question")
}

func TestInteractionAnswersAllowTextOnlyForOrdinaryQuestions(t *testing.T) {
	t.Parallel()
	q := proto.Question{Question: "What should the report say?"}
	ix := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{q}}
	raw := json.RawMessage(`{"#1":"First line, second line."}`)
	got, err := InteractionAnswers(ix, raw)
	if err != nil || got[q.Question] != "First line, second line." {
		t.Fatalf("text answer = %v, %v", got, err)
	}
	for _, raw := range []string{`{"1":""}`, `{"1":" "}`, `{"1":null}`, `{"1":["a","b"]}`} {
		if _, err := InteractionAnswers(ix, json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, kind := range []string{proto.IxPermission, proto.IxPlan, proto.IxScreen, proto.IxElicitation} {
		ix.Kind = kind
		if _, err := InteractionAnswers(ix, raw); err == nil {
			t.Errorf("answered protected %s", kind)
		}
	}
}
