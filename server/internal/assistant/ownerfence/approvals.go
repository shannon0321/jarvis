package ownerfence

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// approvalLabels are what interaction_answer may answer an Agent's permission request with, as its card words them.
var approvalLabels = map[string]string{
	assistantwire.ApprovalAllow: "Allow", assistantwire.ApprovalAlways: "Always allow", assistantwire.ApprovalDeny: "Deny",
}

// ApprovalLabel is decision as the card words it.
func ApprovalLabel(decision string) string { return approvalLabels[decision] }

// ApprovalDecision reads interaction_answer's answers to permission request ix: one entry, whatever its key, whose value
// is Allow, Always allow or Deny in any case. Always allow is only for a card that offers it.
func ApprovalDecision(ix proto.Interaction, args json.RawMessage) (string, error) {
	always := ix.Kind == proto.IxPermission && offersAlways(ix)
	choices := "Allow or Deny"
	if always {
		choices = "Allow, Always allow or Deny"
	}
	var raw map[string]string
	if len(args) == 0 || json.Unmarshal(args, &raw) != nil || len(raw) != 1 {
		return "", fmt.Errorf(`a permission takes one answer, {"1": "Allow"}: %s`, choices)
	}
	for _, said := range raw {
		for decision, label := range approvalLabels {
			if strings.EqualFold(strings.Join(strings.Fields(unquoted(said)), " "), label) && (always || decision != assistantwire.ApprovalAlways) {
				return decision, nil
			}
		}
		return "", fmt.Errorf("%q is not an answer to this permission: %s", said, choices)
	}
	return "", nil // unreachable: raw has one entry
}

// offersAlways: the card offers Always allow, as the web app decides it (web/src/lib/always-scope.ts offersAlways).
func offersAlways(ix proto.Interaction) bool {
	if ix.AlwaysHonored != nil {
		return *ix.AlwaysHonored
	}
	return ix.Agent == "" || ix.Agent == "claude" || ix.AlwaysLabel != ""
}
