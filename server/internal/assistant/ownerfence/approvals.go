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
	always := OffersAlways(ix)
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

// OffersAlways reads the Manager's decision, including an explicit refusal.
// Cards retained from older managers may lack that decision.
func OffersAlways(ix proto.Interaction) bool {
	if ix.Kind != proto.IxPermission {
		return false
	}
	if ix.AlwaysHonored != nil {
		return *ix.AlwaysHonored
	}
	return ix.AlwaysScope != proto.AlwaysNone && (ix.AlwaysLabel != "" || legacyToolCard(ix))
}

func legacyToolCard(ix proto.Interaction) bool {
	return ix.Agent == "" || ix.Agent == "claude"
}

// NodeScope describes an agent's offer before the Manager applies storage and routing policy.
// Keys are opaque except on cards from nodes predating the scope declaration.
func NodeScope(ix proto.Interaction) proto.AlwaysScope {
	switch ix.AlwaysScope {
	case proto.AlwaysTool, proto.AlwaysCommands:
		if ix.AgentPrompt || len(ix.AlwaysKeys) != 0 {
			return ix.AlwaysScope
		}
	case proto.AlwaysDirectory, proto.AlwaysSaved:
		if len(ix.AlwaysKeys) != 0 {
			return ix.AlwaysScope
		}
	case proto.AlwaysNamed, "":
		if strings.TrimSpace(ix.AlwaysLabel) != "" {
			return proto.AlwaysNamed
		}
		if ix.AlwaysScope == "" {
			return legacyScope(ix)
		}
	}
	return proto.AlwaysNone
}

func legacyScope(ix proto.Interaction) proto.AlwaysScope {
	if len(ix.AlwaysKeys) > 0 {
		if len(ix.AlwaysKeys) != 1 {
			return proto.AlwaysSaved
		}
		key := ix.AlwaysKeys[0]
		if (strings.HasPrefix(key, "tool:Read(//") || strings.HasPrefix(key, "tool:Edit(//")) && strings.HasSuffix(key, "/**)") {
			return proto.AlwaysDirectory
		}
		if key != "tool:"+ix.ToolName {
			return proto.AlwaysSaved
		}
	} else if !legacyToolCard(ix) {
		return proto.AlwaysNone
	}
	if ix.ToolName == "Bash" {
		return proto.AlwaysCommands
	}
	return proto.AlwaysTool
}
