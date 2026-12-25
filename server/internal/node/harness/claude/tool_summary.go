package claude

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ToolSummary says what a tool call does in a line, for its permission card and the push of it: the command, the file,
// the address, else its first telling argument, else the tool's name. It is never empty for a named tool.
func ToolSummary(name string, input json.RawMessage) string {
	var m map[string]any
	_ = json.Unmarshal(input, &m)
	pick := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := m[k].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	said := ""
	switch name {
	case "Bash":
		said = pick("command")
	case "Edit", "Write", "Read", "MultiEdit", "NotebookEdit":
		said = pick("file_path", "notebook_path")
	case "WebFetch":
		said = pick("url")
	case "WebSearch":
		said = pick("query")
	}
	if said != "" {
		return said
	}
	if s := pick("description", "command", "path", "url", "query", "prompt"); s != "" {
		return s
	}
	// The summary is a push's body, shown on the lock screen: never an argument named like a credential (#4734).
	if s := proto.ArgGist(input); s != "" {
		return harness.Snippet(s)
	}
	if s := proto.RedactArgs(input); s != "" && s != "{}" && s != "null" {
		return harness.Snippet(s)
	}
	return name
}
