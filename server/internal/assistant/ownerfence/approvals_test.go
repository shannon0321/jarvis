package ownerfence

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestApprovalDecisionReadsTheCardsOwnWords(t *testing.T) {
	claude := proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash"}
	codex := proto.Interaction{Kind: proto.IxPermission, ToolName: "Bash", Agent: "codex"}
	unkept := claude
	unkept.AlwaysHonored = new(false)
	for _, tc := range []struct {
		name, args, want, refusal string
		ix                        proto.Interaction
	}{
		{"allow", `{"1":"Allow"}`, "allow", "", claude},
		{"any key and case", `{"decision":" allow "}`, "allow", "", claude},
		{"quoted", `{"1":"\"Deny\""}`, "deny", "", claude},
		{"always, where the card offers it", `{"1":"always  allow"}`, "always_allow", "", claude},
		{"always, where nothing keeps it", `{"1":"Always allow"}`, "", "Allow or Deny", unkept},
		{"always, on a Codex card that does not name it", `{"1":"Always allow"}`, "", "Allow or Deny", codex},
		{"another word", `{"1":"yes"}`, "", "Allow, Always allow or Deny", claude},
		{"nothing", ``, "", "one answer", claude},
		{"no entry", `{}`, "", "one answer", claude},
		{"two entries", `{"1":"Allow","2":"Deny"}`, "", "one answer", claude},
		{"not a word", `{"1":true}`, "", "one answer", claude},
	} {
		got, err := ApprovalDecision(tc.ix, json.RawMessage(tc.args))
		if got != tc.want || (err == nil) != (tc.refusal == "") || err != nil && !strings.Contains(err.Error(), tc.refusal) {
			t.Errorf("%s: %q, %v; want %q %q", tc.name, got, err, tc.want, tc.refusal)
		}
	}
}
