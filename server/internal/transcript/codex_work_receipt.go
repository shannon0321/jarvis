package transcript

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type codexWorkDisplay struct {
	tool     string
	seq      int
	upgraded bool
}

func (m *Meta) rememberCodexWorkDisplay(id, tool string, seq int) {
	if id == "" || tool == "" {
		return
	}
	if m.codexWorkDisplays == nil {
		m.codexWorkDisplays = make(map[string]codexWorkDisplay)
	}
	m.codexWorkDisplays[id] = codexWorkDisplay{tool: tool, seq: seq}
}

// A later native result with the same ID replaces the display result. It
// takes the native completion's sequence so catch-up readers receive the update.
func (m *Meta) retireCodexWorkDisplay(item *proto.Item, kept, sent *[]proto.Item) bool {
	if !m.Codex || item.WorkReceipt == nil {
		return false
	}
	display := m.codexWorkDisplays[item.ToolUseID]
	if !display.upgraded {
		return false
	}
	for _, batch := range []*[]proto.Item{kept, sent} {
		if batch == nil {
			continue
		}
		rows := *batch
		first := sort.Search(len(rows), func(i int) bool { return rows[i].Seq >= display.seq })
		for i := first; i < len(rows) && rows[i].Seq == display.seq; i++ {
			prior := rows[i]
			if prior.ID != item.ID {
				continue
			}
			if item.Text == "" {
				item.Text = prior.Text
			}
			if item.Facets != nil && item.Facets.Tool == nil && prior.Facets != nil {
				item.Facets.Tool = prior.Facets.Tool
			}
			*batch = slices.Delete(rows, i, i+1)
			break
		}
	}
	return true
}

func codexMCPItems(seq int, it *codexItem, meta *Meta, mk func(int, string, string, string) proto.Item, seen bool) []proto.Item {
	args := it.Arguments
	name := "mcp__" + it.Server + "__" + it.Tool
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	var parts []string
	var images []*proto.Image
	var receipt *proto.WorkReceipt
	tool := turnmodel.WorkReceiptTool(name, args)
	isErr := it.Status == "failed" || len(it.Error) > 0 && string(it.Error) != "null"
	if it.Result != nil {
		isErr = isErr || it.Result.IsError
		if it.ID != "" && (it.Status == "completed" || isErr) {
			receipt = turnmodel.StructuredWorkReceipt(it.Result.StructuredContent, tool, isErr) // a refusal keeps only its code
		}
		for _, c := range it.Result.Content {
			switch {
			case c.Type == "text":
				parts = append(parts, c.Text)
			case c.Type == "image" && c.Data != "" && len(c.Data) <= maxImageLen && strings.HasPrefix(c.MimeType, "image/"):
				images = append(images, &proto.Image{Mime: c.MimeType, Data: c.Data})
			}
		}
		if len(parts) == 0 && tool == "" && len(it.Result.StructuredContent) != 0 &&
			turnmodel.CollaborationCall(&proto.Item{ToolName: name, ToolInput: args}) != nil {
			parts = append(parts, string(it.Result.StructuredContent))
		}
	}
	if len(parts) == 0 && isErr && len(it.Error) > 0 {
		parts = append(parts, string(it.Error))
	}
	if seen {
		if display := meta.codexWorkDisplays[it.ID]; receipt != nil && !isErr && display.tool == tool && !display.upgraded {
			display.upgraded = true
			meta.codexWorkDisplays[it.ID] = display
			text := strings.Join(parts, "\n")
			result := mk(1, it.ID, "user", proto.KindToolResult)
			result.ToolUseID, result.Text, result.WorkReceipt = it.ID, meta.projectCodexText(text), receipt
			turnmodel.ProjectWorkOperation(&result, receipt.Tool)
			result.Outcome = &proto.ToolOutcome{Status: proto.OutcomeOK, Tail: outputTail(text)}
			if call := turnmodel.CollaborationCall(&proto.Item{ToolName: name, ToolInput: args}); call != nil {
				result.Facets = &proto.ItemFacets{ParentID: it.ID, Collaboration: turnmodel.WorkCollaborationResult(*call, &result)}
			}
			return []proto.Item{result}
		}
		return nil
	}
	if receipt == nil && !isErr && it.Status == "completed" {
		meta.rememberCodexWorkDisplay(it.ID, tool, seq)
	}
	items := codexTool(meta, mk, it.ID, name, args, strings.Join(parts, "\n"), isErr)
	items[1].Outcome.Status = codexStatus(it.Status, isErr)
	items[1].WorkReceipt = receipt
	if receipt != nil {
		turnmodel.ProjectWorkOperation(&items[1], tool)
	}
	if len(images) > 0 {
		meta.ContextStats.ToolOutputBytes += int64(len(images)) * imageTokenBytesEstimate
	}
	for j, img := range images { // after the result, on the call's card, as a Claude tool result's pictures are
		im := mk(2+j, it.ID, "user", proto.KindImage)
		im.ToolUseID, im.Image = it.ID, img
		items = append(items, im)
	}
	return items
}
