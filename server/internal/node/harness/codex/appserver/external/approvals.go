package external

import (
	"cmp"
	"encoding/json"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ObservedCard fills the card and returns its native reply encoder. The caller
// must verify that the observed request still belongs to the joined writer
// before replying. Unrecognized requests have no reply encoder.
func ObservedCard(method string, r codex.CardRequest, ix *proto.Interaction, paths []string, mode string) func(proto.Resolution) (any, bool) {
	r.PopulateCard(method, ix, paths)
	var response func(proto.Resolution) (any, bool)
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		if method == "item/commandExecution/requestApproval" {
			ix.AlwaysLabel, ix.Summary = "本会话不再问这个命令", r.Command
		} else {
			ix.AlwaysLabel = "本会话不再问这些文件"
			ix.Summary = strings.Join(paths, "\n")
			if ix.Summary == "" {
				ix.Summary = cmp.Or(r.GrantRoot, "修改文件")
			}
		}
		response = func(res proto.Resolution) (any, bool) {
			if res.Allow == nil {
				return nil, false
			}
			d := "decline"
			if *res.Allow {
				d = "accept"
				if res.Always {
					d = "acceptForSession"
				}
			}
			return map[string]any{"decision": d}, true
		}
	case "item/permissions/requestApproval":
		ix.Summary = "Codex 要更多权限：" + compactJSON(r.Permissions)
		ix.AlwaysLabel = "本会话都给这些权限"
		response = func(res proto.Resolution) (any, bool) {
			if res.Allow == nil {
				return nil, false
			}
			return r.PermissionReply(res, true), true
		}
	case "item/tool/requestUserInput":
		if !r.ValidQuestions() {
			return nil
		}
		if accept, ok := r.MCPApproval(method); ok && mode == proto.ModeBypass {
			ix.Kind, ix.ToolName, ix.Summary = proto.IxPermission, "MCP", r.Questions[0].Question
			ix.Questions = nil
			response = func(res proto.Resolution) (any, bool) {
				if res.UserAllowed() {
					return accept, true
				}
				return r.QuestionReply(proto.Resolution{}), res.UserDenied()
			}
		} else {
			response = r.ObservedQuestionReply
		}
	case "mcpServer/elicitation/request":
		if r.Meta.Kind != "mcp_tool_call" {
			if !r.ElicitationCard(ix) {
				return nil
			}
			response = func(res proto.Resolution) (any, bool) {
				return codex.ElicitationReply(ix.Elicitation, res, nil), res.Action != ""
			}
			break
		}
		response = func(res proto.Resolution) (any, bool) {
			if res.Allow == nil {
				return nil, false
			}
			action := "decline"
			var content any
			if *res.Allow {
				action = "accept"
				content = map[string]any{}
			}
			return map[string]any{"action": action, "content": content, "_meta": nil}, true
		}
	default:
		return nil
	}
	return response
}

// compactJSON is a raw JSON value on one line.
func compactJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// RequestInteraction projects a native request before the host admits its card.
func RequestInteraction(machineID, server, generation string, request json.RawMessage, r codex.CardRequest, session, cwd, title string, now time.Time) proto.Interaction {
	return proto.Interaction{
		ID: appserver.ObservedRequestID(machineID, server, generation, r.ThreadID, request), SessionID: session,
		Cwd: cmp.Or(r.Cwd, cwd), SessionTitle: title, CreatedAt: now.UTC(), ExpiresAt: now.Add(nodeclient.HookTimeout).UTC(),
		ToolUseID: r.ItemID, Agent: "codex", Reason: strings.TrimSpace(r.Reason),
	}
}

// DecodeObservedRequest leaves admission and reply authority to the host.
func DecodeObservedRequest(id, params json.RawMessage) (codex.CardRequest, string, bool) {
	var request codex.CardRequest
	if json.Unmarshal(params, &request) != nil {
		return codex.CardRequest{}, "", false
	}
	key := appserver.RequestKey(id)
	return request, key, key != ""
}
