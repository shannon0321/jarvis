package codex

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CardRequest is the native request shared by the companion, assistant and observer.
type CardRequest struct {
	ThreadID   string `json:"threadId"`
	TurnID     string `json:"turnId"`
	ItemID     string `json:"itemId"`
	ApprovalID string `json:"approvalId"`
	Kind       string `json:"kind"`
	Reason     string `json:"reason"`
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	GrantRoot  string `json:"grantRoot"`
	ServerName string `json:"serverName"`
	Message    string `json:"message"`
	Mode       string `json:"mode"`
	Meta       struct {
		Kind       string         `json:"codex_approval_kind"`
		ToolParams map[string]any `json:"tool_params"`
	} `json:"_meta"`
	URL             string          `json:"url"`
	ElicitationID   string          `json:"elicitationId"`
	RequestedSchema json.RawMessage `json:"requestedSchema"`
	IsBlocking      *bool           `json:"isBlocking"`
	Questions       []struct {
		IsSecret bool   `json:"isSecret"`
		IsOther  bool   `json:"isOther"`
		ID       string `json:"id"`
		Header   string `json:"header"`
		Question string `json:"question"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions"`
	Permissions json.RawMessage `json:"permissions"`
}

// legacyRequest maps the v1 command and patch requests into their v2 equivalents.
func legacyRequest(method string, raw json.RawMessage) (CardRequest, bool) {
	var old struct {
		ConversationID, CallID, Reason, GrantRoot string
		Command                                   []string
		FileChanges                               map[string]json.RawMessage
	}
	if json.Unmarshal(raw, &old) != nil || old.ConversationID == "" || old.CallID == "" {
		return CardRequest{}, false
	}
	req := CardRequest{ThreadID: old.ConversationID, ItemID: old.CallID, Reason: old.Reason}
	if method == "execCommandApproval" {
		req.Command = strings.Join(old.Command, " ")
		return req, len(old.Command) > 0
	}
	req.GrantRoot = strings.TrimSpace(strings.Join(append([]string{old.GrantRoot}, slices.Sorted(maps.Keys(old.FileChanges))...), "\n"))
	return req, req.GrantRoot != ""
}

// ElicitationCard projects supported forms and links. Verification challenges
// have no generic form response and remain with the native client.
func (r CardRequest) ElicitationCard(card *proto.Interaction) bool {
	e, ok := buildCodexElicitation(cmp.Or(r.Mode, "form"), r.Message, r.ElicitationID, r.URL, r.RequestedSchema)
	if !ok || r.ServerName == "" {
		return false
	}
	card.Kind, card.MCPServerName, card.Summary, card.Elicitation = proto.IxElicitation, r.ServerName, r.Message, e
	return true
}

// ObservedQuestionReply never answers an incomplete question on a shared server.
func (r CardRequest) ObservedQuestionReply(res proto.Resolution) (any, bool) {
	if !res.Cancel && !r.hasSecrets() {
		for _, q := range r.Questions {
			if _, ok := res.Answers[q.Question]; !ok {
				return nil, false
			}
		}
	}
	return r.QuestionReply(res), true
}

// PermissionReply grants only the requested scopes, for a turn unless the answer
// explicitly chose a session grant on the shared server.
func (r CardRequest) PermissionReply(res proto.Resolution, session bool) map[string]any {
	grant, scope := map[string]any{}, "turn"
	if res.Allowed() {
		grant = r.PermissionGrant()
		if session && res.Always {
			scope = "session"
		}
	}
	return map[string]any{"permissions": grant, "scope": scope}
}

// ownerChoice recognizes connector approvals carried over the question RPC.
// They must retain their choices without becoming delegated authorizations.
func (r CardRequest) ownerChoice() bool {
	for _, q := range r.Questions {
		if q.ID == "mcp_tool_call_approval" || strings.EqualFold(q.Header, "Approval") {
			return true
		}
	}
	return false
}

// QuestionReply maps the original question text to its native ID. A write-in
// answer (isOther) travels as text, never as a synthesized option label.
func (r CardRequest) QuestionReply(answer proto.Resolution) map[string]any {
	answers := map[string]any{}
	if !answer.Cancel && !answer.Dismiss && !(answer.AnsweredBy != "" && r.ownerChoice()) {
		fields := r.hasSecrets()
		for _, q := range r.Questions {
			a, ok := answer.Answers[q.Question]
			if fields {
				a, ok = answer.Values[q.ID]
				ok = ok && answer.UserAllowed()
			}
			if ok && len(q.Options) > 0 && !q.IsOther && answer.AnsweredBy == proto.AnsweredByAssistant {
				ok = false
				for _, o := range q.Options {
					if o.Label == a {
						ok = true
						break
					}
				}
			}
			if ok {
				answers[q.ID] = map[string]any{"answers": []string{a}}
			}
		}
	}
	return map[string]any{"answers": answers}
}

// PopulateCard projects the native request fields shared by assistant and observed interactions.
// Callers attach identity, authorization and the scopes their connection can grant.
func (r CardRequest) PopulateCard(method string, card *proto.Interaction, paths []string) {
	switch method {
	case "item/commandExecution/requestApproval", "execCommandApproval":
		card.Kind, card.ToolName = proto.IxPermission, "Bash"
		card.ToolInput, _ = json.Marshal(map[string]string{"command": r.Command})
	case "item/fileChange/requestApproval", "applyPatchApproval":
		card.Kind, card.ToolName = proto.IxPermission, "Edit"
		file := r.GrantRoot
		for _, path := range paths {
			if path != "" {
				file = path
				break
			}
		}
		card.ToolInput, _ = json.Marshal(map[string]string{"file_path": file})
	case "item/permissions/requestApproval":
		card.Kind, card.ToolName, card.ToolInput = proto.IxPermission, "权限", r.Permissions // i18n-ignore: legacy tool name
	case "mcpServer/elicitation/request":
		card.Kind, card.ToolName, card.Summary = proto.IxPermission, "mcp__"+r.ServerName, r.Message
		card.ToolInput, _ = json.Marshal(r.Meta.ToolParams)
	case "item/tool/requestUserInput":
		card.ToolName = "request_user_input"
		if r.hasSecrets() {
			// Only the owner's protected fields can carry secret input. Keep
			// a mixed form atomic and out of assistant delegation and history.
			card.Kind, card.Secret = proto.IxPermission, true
			for _, q := range r.Questions {
				card.Fields = append(card.Fields, proto.Field{Key: q.ID, Label: q.Question, Secret: true})
			}
			return
		}
		card.Kind, card.CanCancel = proto.IxQuestion, true
		if r.ownerChoice() {
			card.Reversible = new(false)
		}
		for _, q := range r.Questions {
			row := proto.Question{Question: q.Question, Header: q.Header}
			for _, option := range q.Options {
				row.Options = append(row.Options, proto.QuestionOption{Label: option.Label, Description: option.Description})
			}
			card.Questions = append(card.Questions, row)
		}
	}
}

// PermissionGrant preserves only the scopes actually requested by the app-server.
func (r CardRequest) PermissionGrant() map[string]any {
	permissions := map[string]any{}
	_ = json.Unmarshal(r.Permissions, &permissions)
	for key, scope := range permissions {
		if scope == nil {
			delete(permissions, key)
		}
	}
	if permissions == nil {
		return map[string]any{}
	}
	return permissions
}

func (r CardRequest) hasSecrets() bool {
	for _, q := range r.Questions {
		if q.IsSecret {
			return true
		}
	}
	return false
}

// ValidQuestions checks both answer keys before anything can be sent.
func (r CardRequest) ValidQuestions() bool {
	ids, texts := map[string]bool{}, map[string]bool{}
	for _, q := range r.Questions {
		text := strings.TrimSpace(q.Question)
		if q.ID == "" || ids[q.ID] || text == "" || texts[text] {
			return false
		}
		ids[q.ID], texts[text] = true, true
	}
	return len(ids) > 0
}

// AsyncQuestion projects a completed agentMessage, never a plain Markdown list.
func AsyncQuestion(session, cwd, cardID, id string, raw json.RawMessage, now time.Time, wait time.Duration) (proto.Interaction, bool) {
	var item struct {
		Delivery  string `json:"delivery"`
		Questions []struct {
			Title   string   `json:"title"`
			Options []string `json:"options"`
		} `json:"questions"`
	}
	if id == "" || json.Unmarshal(raw, &item) != nil || item.Delivery != "async" || len(item.Questions) == 0 {
		return proto.Interaction{}, false
	}
	ix := proto.Interaction{
		ID: cardID, SessionID: session,
		Cwd: cwd, CreatedAt: now.UTC(), ExpiresAt: now.Add(wait).UTC(),
		Kind: proto.IxQuestion, Agent: "codex", ToolName: proto.CodexAsyncQuestion, ToolUseID: id, CanCancel: true, Resumable: true,
	}
	for _, q := range item.Questions {
		if strings.TrimSpace(q.Title) == "" {
			return proto.Interaction{}, false
		}
		question := proto.Question{Question: q.Title}
		for _, option := range q.Options {
			question.Options = append(question.Options, proto.QuestionOption{Label: option})
		}
		ix.Questions = append(ix.Questions, question)
	}
	return ix, !proto.HasDuplicateQuestionText(ix.Questions)
}
