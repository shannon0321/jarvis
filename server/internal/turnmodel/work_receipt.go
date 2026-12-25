package turnmodel

import (
	"encoding/json"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// WorkReceiptTool identifies a receipt-producing MCP call from its native name and arguments.
func WorkReceiptTool(name string, args json.RawMessage) string {
	server, tool, ok := SplitMCP(name)
	server = strings.TrimPrefix(server, "plugin_")
	if !ok || server != "persona" && server != "jarvis" {
		return ""
	}
	if tool == "persona_call" {
		var call struct {
			Name     string   `json:"name"`
			Describe bool     `json:"describe"`
			Load     []string `json:"load"`
			Query    string   `json:"query"`
			Cursor   string   `json:"cursor"`
		}
		if json.Unmarshal(args, &call) != nil || call.Describe || len(call.Load) != 0 || call.Query != "" || call.Cursor != "" {
			return ""
		}
		tool = call.Name
	}
	switch tool {
	case "agent_send", "task_plan":
		return tool
	}
	return ""
}

// MCPReceipt reads the receipt fields from a native MCP result object.
type MCPReceipt struct {
	IsError    bool               `json:"isError"`
	Structured workReceiptContent `json:"structuredContent"`
}

type workReceiptContent struct {
	Work *proto.WorkReceipt `json:"persona_work_receipt"`
}

// HasWorkReceipt reports whether the native result contains a receipt object.
func (r MCPReceipt) HasWorkReceipt() bool { return r.Structured.Work != nil }

// StructuredWorkReceipt reads the structuredContent member when the native
// adapter decodes the rest of the result independently; isError is the result's.
func StructuredWorkReceipt(raw json.RawMessage, tool string, isError bool) *proto.WorkReceipt {
	var content workReceiptContent
	if tool == "" || len(raw) == 0 || json.Unmarshal(raw, &content) != nil {
		return nil
	}
	return MCPReceipt{IsError: isError, Structured: content}.ForTool(tool)
}

// ForTool validates the receipt after the adapter establishes the call's identity and terminal status. An error
// result keeps only its refusal code (refusalReceipt); a successful one keeps a complete dispatch receipt.
func (r MCPReceipt) ForTool(tool string) *proto.WorkReceipt {
	if r.IsError {
		return refusalReceipt(r.Structured.Work, tool)
	}
	return workReceipt(r.Structured.Work, tool)
}

// refusalReceipt is the code of a refused call (proto.WorkRefusal) and why in the owner's words, with nothing else of
// the receipt. A failed delivery's receipt names its input, and its reason is a delivery code, not words.
func refusalReceipt(r *proto.WorkReceipt, tool string) *proto.WorkReceipt {
	if r == nil || r.V != 1 || r.Tool != tool || tool != "agent_send" && tool != "task_plan" {
		return nil
	}
	out := &proto.WorkReceipt{V: 1, Tool: tool, ErrorCode: r.ErrorCode}
	if r.InputID == "" && r.Delivery == "" {
		out.Reason = textfmt.Clip(r.Reason, refusalReasonRunes)
	}
	if out.ErrorCode == "" && out.Reason == "" {
		return nil
	}
	return out
}

// refusalReasonRunes bounds the reason a refusal keeps in the transcript.
const refusalReasonRunes = 240

func workReceipt(r *proto.WorkReceipt, tool string) *proto.WorkReceipt {
	if r == nil || r.V != 1 || r.Tool != tool || r.ErrorCode != "" {
		return nil
	}
	switch tool {
	case "agent_send":
		machine, session := r.MachineID, r.SessionID
		if mid, sid, qualified := strings.Cut(session, "/"); qualified {
			machine, session = strings.TrimSpace(mid), strings.TrimSpace(sid)
		}
		sid, err := proto.ParseSessionID(session)
		if machine == "" || strings.Contains(machine, "/") || err != nil {
			return nil
		}
		if r.MachineID != machine || r.SessionID != string(sid) {
			canonical := *r
			canonical.MachineID, canonical.SessionID = machine, string(sid)
			r = &canonical
		}
		if r.InteractionID != "" {
			if r.Delivery == "delivered" && r.InputID == "" && r.At == "" && r.TodoID == "" {
				return r
			}
			return nil
		}
		switch r.Delivery {
		case proto.InputAccepted, proto.InputVisible, "delivered", "waiting":
			if r.InputID == "" {
				return nil
			}
		case proto.InputHeld, proto.InputExpired, proto.InputUnconfirmed, "failed", "delivering":
			if r.TodoID != "" {
				return nil
			}
		default:
			return nil
		}
	case "task_plan":
		if r.InteractionID != "" || r.PlanID == "" || r.Count < len(r.TodoIDs) {
			return nil
		}
		for _, id := range r.TodoIDs {
			if id == "" {
				return nil
			}
		}
	default:
		return nil
	}
	return r
}

// ProjectWorkOperation carries the confirmed receipt independently of the result's evidence.
func ProjectWorkOperation(item *proto.Item, tool string) {
	if item.ToolUseID == "" || tool == "" {
		return
	}
	kind := tool
	if tool == "task_plan" {
		kind = "task_dispatch"
	}
	operation := &proto.WorkOperation{ID: item.ToolUseID, Kind: kind, Outcome: "unknown", Evidence: "missing"}
	item.WorkOperation = operation
	if item.IsError {
		operation.Outcome = "failed"
		if refusalReceipt(item.WorkReceipt, tool) != nil {
			operation.Evidence = "structured"
		}
		return
	}
	receipt := workReceipt(item.WorkReceipt, tool)
	if receipt == nil {
		if item.WorkReceipt != nil || item.FullSize != 0 {
			operation.Evidence = "invalid"
		}
		return
	}
	operation.Evidence = "structured"
	operation.InputID, operation.PlanID, operation.TodoIDs = receipt.InputID, receipt.PlanID, receipt.TodoIDs
	if tool == "agent_send" {
		operation.MachineID, operation.SessionID = receipt.MachineID, proto.SessionID(receipt.SessionID)
		operation.SessionTitle = receipt.SessionTitle
	}
	switch {
	case receipt.InteractionID != "":
		operation.Kind, operation.Outcome = "interaction_answer", "delivered"
	case tool == "task_plan":
		operation.Outcome = "accepted"
	case receipt.TodoID != "":
		operation.Kind, operation.Outcome = "task_dispatch", receipt.Delivery
		operation.TodoIDs = []string{receipt.TodoID}
	default:
		operation.Outcome = receipt.Delivery
	}
}
