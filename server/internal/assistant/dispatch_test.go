package assistant

import "github.com/shannon0321/jarvis/server/internal/proto"

func toolListed(tools []proto.Tool, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// resultText is a tool result's text.
func resultText(res proto.ToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}
	return res.Content[0].Text
}
