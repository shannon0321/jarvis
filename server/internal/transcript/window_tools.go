package transcript

import (
	"bytes"
	"io"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

var claudeToolResultMarker = []byte(`"type":"tool_result"`)

// A split window can show a result before it displays its call. Project only
// the earlier calls needed by results in this batch through the normal parser.
func (f *File) seedSplitTools(fh io.ReaderAt, w *window, b int, data []byte, meta *Meta) {
	data = data[:bytes.LastIndexByte(data, '\n')+1]
	if !w.splitTurn || b <= 1 || f.sources.Agent == "" || !bytes.Contains(data, claudeToolResultMarker) {
		return
	}
	seen := make(map[string]bool)
	missing := make(map[string]bool)
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		if !bytes.Contains(line, claudeToolResultMarker) && !bytes.Contains(line, []byte(`"type":"tool_use"`)) {
			continue
		}
		var record struct {
			Message struct {
				Content []struct {
					Type      string `json:"type"`
					ID        string `json:"id"`
					ToolUseID string `json:"tool_use_id"`
				} `json:"content"`
			} `json:"message"`
		}
		if unmarshalLine(line, &record) != nil {
			continue
		}
		for _, block := range record.Message.Content {
			switch block.Type {
			case "tool_use":
				seen[block.ID] = true
			case "tool_result":
				id := block.ToolUseID
				if id != "" && !seen[id] && meta.facetTools[id].facets == nil {
					missing[id] = true
				}
			}
		}
	}
	for id := range missing {
		var tool projectedTool
		lastMatchingMention(fh, w.starts, w.starts[b-1], 0, [][]byte{quoteID(id)}, func(n int) bool {
			line := make([]byte, w.starts[n]-w.starts[n-1])
			if _, err := fh.ReadAt(line, w.starts[n-1]); err != nil {
				return false
			}
			probe := Meta{Sidechain: meta.Sidechain}
			for _, item := range f.parseLine(n, line, &probe) {
				if item.ToolUseID != id {
					continue
				}
				switch item.Kind {
				case proto.KindToolUse:
					tool = probe.facetTools[id]
					return true
				case proto.KindToolResult:
					if turnmodel.ToolStatusOfResult(&item) != proto.ToolStatusBackground {
						tool = projectedTool{}
						return true
					}
				}
			}
			return false
		})
		if tool.facets != nil {
			if meta.facetTools == nil {
				meta.facetTools = make(map[string]projectedTool)
			}
			meta.facetTools[id] = tool
		}
	}
}
