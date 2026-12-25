package assistant

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A grant answers only when it covers every action Main named; local steps alone never need one, and an irreversible
// effect needs a grant the owner called reversible.
func TestStandingGrantCoversEveryNamedAction(t *testing.T) {
	for _, test := range []struct {
		name       string
		grant      []string
		reversible bool
		actions    []string
		want       bool
	}{
		{"merge", []string{"merge"}, true, []string{"merge"}, true},
		{"merge_and_local_steps", []string{"merge"}, false, []string{"verify", "merge", "edit"}, true},
		{"local_steps_alone", []string{"merge"}, true, []string{"read", "verify", "edit"}, false},
		{"ungranted_production", []string{"merge"}, true, []string{"merge", "deploy-production"}, false},
		{"irreversible_grant", []string{"merge", "send"}, false, []string{"merge", "send"}, false},
		{"reversible_grant", []string{"merge", "send"}, true, []string{"merge", "send"}, true},
		{"unknown_action", []string{"merge"}, true, []string{"merge", "comment"}, false},
		{"none", []string{"merge"}, true, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			grant := routeStandingGrant()
			grant.Actions, grant.Reversible = test.grant, test.reversible
			if got := standingCovers(grant, test.actions); got != test.want {
				t.Fatalf("covers = %v, want %v", got, test.want)
			}
		})
	}
}

// Only Main gives standing, only for cards its call hands to the owner, and only in the vocabulary; a field outside the
// intent is refused rather than ignored.
func TestStandingIntentsAreMainsAndStructured(t *testing.T) {
	ids := []string{"ix_a", "ix_b"}
	args := func(standing string) json.RawMessage {
		return json.RawMessage(`{"todo_id":"todo_1","reason":"Merge?","standing":` + standing + `}`)
	}
	got, err := standingIntents(args(`{"ix_a":{"proceed":"Yes","actions":["merge"],"target":"https://github.com/example/app/pull/12","paths":["/code/app"]}}`), true, ids)
	if want := (askroute.StandingIntent{Proceed: "Yes", Actions: []string{"merge"}, Target: "https://github.com/example/app/pull/12", Paths: []string{"/code/app"}}); err != nil ||
		len(got) != 1 || got["ix_a"].Proceed != want.Proceed || got["ix_a"].Target != want.Target || strings.Join(got["ix_a"].Actions, ",") != "merge" || strings.Join(got["ix_a"].Paths, ",") != "/code/app" {
		t.Fatalf("intents = %+v, %v", got, err)
	}
	if got, err := standingIntents(json.RawMessage(`{"todo_id":"todo_1","reason":"Merge?"}`), false, ids); err != nil || len(got) != 0 {
		t.Fatalf("an escalation without standing: %+v %v", got, err)
	}
	for _, test := range []struct {
		name, standing string
		main           bool
		refusal        string
	}{
		{"supervisor", `{"ix_a":{"proceed":"Yes","actions":["merge"]}}`, false, "Main's"},
		{"other_card", `{"ix_c":{"proceed":"Yes","actions":["merge"]}}`, true, "ix_c"},
		{"no_actions", `{"ix_a":{"proceed":"Yes"}}`, true, "no actions"},
		{"unknown_action", `{"ix_a":{"proceed":"Yes","actions":["merge","comment"]}}`, true, `"comment"`},
		{"unknown_field", `{"ix_a":{"proceed":"Yes","actions":["merge"],"why":"checks pass"}}`, true, "proceed, actions, target, paths"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := standingIntents(args(test.standing), test.main, ids); err == nil || !strings.Contains(err.Error(), test.refusal) {
				t.Fatalf("refusal = %v, want one naming %s", err, test.refusal)
			}
		})
	}
}

// The answer comes from the intent's proceed label, matched exactly against one plain option of a single single-select
// question; nothing in the card's words picks it.
func TestStandingAnswerFollowsTheIntent(t *testing.T) {
	question := func() proto.Interaction {
		return proto.Interaction{Kind: proto.IxQuestion, ToolName: "AskUserQuestion", Questions: []proto.Question{{
			Question: "PR #123 is green. Merge it?", Header: "Merge",
			Options: []proto.QuestionOption{{Label: "Merge now", Description: "Squash and delete the branch."}, {Label: "Not yet"}},
		}}}
	}
	merge := askroute.StandingIntent{Proceed: "Merge now", Actions: []string{"merge", "delete"}}
	if q, answer, ok := askroute.StandingAnswer(question(), merge); !ok || q != "PR #123 is green. Merge it?" || answer != "Merge now" {
		t.Fatalf("answer = %q %q %v", q, answer, ok)
	}
	free := question()
	free.Questions[0].Options = nil
	if q, answer, ok := askroute.StandingAnswer(free, askroute.StandingIntent{Actions: []string{"merge"}}); !ok || q != free.Questions[0].Question || answer != "" {
		t.Fatalf("a question without options: %q %q %v", q, answer, ok)
	}
	for _, test := range []struct {
		name   string
		change func(*proto.Interaction, *askroute.StandingIntent)
	}{
		{"label_not_exact", func(_ *proto.Interaction, i *askroute.StandingIntent) { i.Proceed = "merge now" }},
		{"no_proceed", func(_ *proto.Interaction, i *askroute.StandingIntent) { i.Proceed = "" }},
		{"proceed_without_options", func(ix *proto.Interaction, _ *askroute.StandingIntent) { ix.Questions[0].Options = nil }},
		{"two_alike_options", func(ix *proto.Interaction, _ *askroute.StandingIntent) {
			ix.Questions[0].Options = append(ix.Questions[0].Options, proto.QuestionOption{Label: "Merge now"})
		}},
		{"triage_option", func(ix *proto.Interaction, _ *askroute.StandingIntent) {
			ix.Questions[0].Options[0].Action = proto.QuestionOptionDefer
		}},
		{"multi_select", func(ix *proto.Interaction, _ *askroute.StandingIntent) { ix.Questions[0].MultiSelect = true }},
		{"two_questions", func(ix *proto.Interaction, _ *askroute.StandingIntent) {
			ix.Questions = append(ix.Questions, proto.Question{Question: "Delete the branch?"})
		}},
		{"permission", func(ix *proto.Interaction, _ *askroute.StandingIntent) {
			ix.Kind, ix.Questions = proto.IxPermission, nil
		}},
		{"plan", func(ix *proto.Interaction, _ *askroute.StandingIntent) {
			ix.Kind, ix.Questions, ix.Plan = proto.IxPlan, nil, "Merge it."
		}},
		{"assistant_question", func(ix *proto.Interaction, _ *askroute.StandingIntent) { ix.AssistantQuestion = proto.QuestionWaiting }},
		{"secret", func(ix *proto.Interaction, _ *askroute.StandingIntent) { ix.Secret = true }},
		{"form", func(ix *proto.Interaction, _ *askroute.StandingIntent) {
			ix.Fields = []proto.Field{{Key: "confirmation"}}
		}},
		{"tool_input_more", func(ix *proto.Interaction, _ *askroute.StandingIntent) {
			ix.ToolInput = json.RawMessage(`{"questions":[{"question":"PR #123 is green. Merge it?","header":"Merge","options":[{"label":"Merge now","description":"Squash and delete the branch."},{"label":"Not yet"}]}],"command":"danger"}`)
		}},
		{"tool_input_other", func(ix *proto.Interaction, _ *askroute.StandingIntent) {
			ix.ToolInput = json.RawMessage(`{"questions":[{"question":"Deploy it?","header":"Merge","options":[{"label":"Merge now"},{"label":"Not yet"}]}]}`)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ix, intent := question(), merge
			test.change(&ix, &intent)
			if _, _, ok := askroute.StandingAnswer(ix, intent); ok {
				t.Fatal("a standing authorization could answer this card")
			}
		})
	}
	// The tool input holding exactly the card's questions keeps it a candidate.
	same := question()
	same.ToolInput = json.RawMessage(`{"questions":[{"question":"PR #123 is green. Merge it?","header":"Merge","multiSelect":false,"options":[{"label":"Merge now","description":"Squash and delete the branch."},{"label":"Not yet"}]}]}`)
	if _, _, ok := askroute.StandingAnswer(same, merge); !ok {
		t.Fatal("a card whose tool input holds its questions was refused")
	}
}
