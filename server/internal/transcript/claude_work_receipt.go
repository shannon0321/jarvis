package transcript

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// ClaudeWorkReceipt reads live toolUseResult after the adapter matches the native call ID.
func ClaudeWorkReceipt(raw, content, rawDenial json.RawMessage, tool string, isError bool) *proto.WorkReceipt {
	var record claudeToolResult
	status := proto.ToolStatusCompleted
	if raw = bytes.TrimSpace(raw); len(raw) > 0 && raw[0] == '"' {
		record.stringResult = raw
		text, _ := toolResultContent(content)
		var denial denialKind
		_ = denial.UnmarshalJSON(rawDenial)
		item := proto.Item{IsError: isError, Outcome: claudeOutcome(text, isError, &record, string(denial))}
		status = turnmodel.ToolStatusOfResult(&item)
	} else if json.Unmarshal(raw, &record.MCPReceipt) != nil {
		return nil
	}
	return record.receiptCandidate(status, isError).ForTool(tool)
}

// receiptCandidate decodes the native payload before history ever looks for its parent call.
// ForTool validates the candidate against the paired tool.
func (r *claudeToolResult) receiptCandidate(status string, isError bool) turnmodel.MCPReceipt {
	if status != proto.ToolStatusCompleted && status != proto.ToolStatusFailed {
		return turnmodel.MCPReceipt{}
	}
	result := r.MCPReceipt
	result.IsError = result.IsError || isError
	if len(r.stringResult) == 0 {
		return result
	}
	if status != proto.ToolStatusCompleted || result.IsError {
		return turnmodel.MCPReceipt{}
	}
	// Claude can record structuredContent as one JSON string. Decode the whole value once.
	var text string
	var content struct {
		Work    *proto.WorkReceipt `json:"persona_work_receipt"`
		IsError bool               `json:"isError"`
	}
	if jsonv2.Unmarshal(r.stringResult, &text) != nil || jsonv2.Unmarshal([]byte(text), &content) != nil || content.IsError {
		return turnmodel.MCPReceipt{}
	}
	result.Structured.Work = content.Work
	return result
}

// A native result can name its call's assistant record before a cold window.
// Consult that prefix only for a result carrying a receipt and a parent UUID.
func newClaudeReceiptParent(fh io.ReaderAt, w *window, start int, sidechain bool) func(string, string) string {
	if start <= 1 || w.codex {
		return nil
	}
	return func(parent, callID string) string {
		end := w.starts[start-1]
		needle := [][]byte{quoteID(parent)}
		for end > 0 {
			n := lastMention(fh, w.starts, end, needle)
			if n == 0 {
				break
			}
			at := w.starts[n-1]
			line := make([]byte, w.starts[n]-at)
			if _, err := fh.ReadAt(line, at); err != nil {
				break
			}
			end = at
			var e ClaudeLine
			if DecodeClaudeLine(line, &e) != nil || e.UUID != parent {
				continue
			}
			if e.Type != "assistant" || e.IsMeta || e.IsCompactSummary || e.IsSynthetic || e.IsSidechain && !sidechain || e.Message == nil || e.Message.Model == "<synthetic>" {
				break
			}
			var blocks []block
			if unmarshalLine(e.Message.Content, &blocks) == nil {
				for _, b := range blocks {
					if b.Type == "tool_use" && b.ID == callID {
						return turnmodel.WorkReceiptTool(b.Name, b.Input)
					}
				}
			}
			break
		}
		return ""
	}
}
