package proto

import "encoding/json"

// Tool is an MCP tool definition.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	// Shell are the words that run a gated command's tool in a shell instead (its command, its skill's script): a
	// runtime refuses them in an assistant conversation's shell, where the gate and its credentials are not, and points
	// at the tool.
	Shell []string `json:"shell,omitempty"`
	// DeferLoading: not declared up front; personad mcp exposes it through persona_call until selected. The manager
	// marks it from its disclosure table (assistant/sessioncap). Older MCP servers advertise the name without
	// alwaysLoad so Claude Code can find it with ToolSearch.
	DeferLoading bool `json:"defer_loading,omitempty"`
	// CoreRank: the place from 1 of a tool declared up front, the role's floor first. personad mcp declares the tools in
	// this order, which decides what a runtime that can declare only so many (Antigravity) gets up front. 0: not
	// declared up front, or an older manager, which ranked only the tools an assistant conversation calls most.
	CoreRank int `json:"core_rank,omitempty"`
	// Fill: assistant.load_all_tools is on and the tool is not in the kind's table. The extension schemas and SDKs
	// declare it, so the manager still sets it; no current program reads it.
	Fill bool `json:"fill,omitempty"`
	// WorkGuideTool is discoverable on demand in an opted-in Assistant conversation.
	// Older MCP servers ignore it and keep advertising the original tool.
	WorkGuideTool bool `json:"work_guide_tool,omitempty"`
	// Exposure is how the manager discloses the tool: ExposureEager or ExposureLazy, which DeferLoading says too.
	// Empty from an older manager.
	Exposure string `json:"exposure,omitempty"`
}

// A tool's Exposure.
const (
	ExposureEager = "eager"
	ExposureLazy  = "lazy"
)

// MCPToolsSnapshot is the node's local MCP discovery reply. A missing Assistant
// is an older node that did not report its verified role.
type MCPToolsSnapshot struct {
	Tools     []Tool `json:"tools"`
	Error     string `json:"error,omitempty"`
	Revision  string `json:"revision,omitempty"`
	Session   string `json:"session,omitempty"`
	Unchanged bool   `json:"unchanged,omitempty"`
	Assistant *bool  `json:"assistant,omitempty"`
	// CallLedger: the node keeps its tool calls by attempt id (ToolResult.CallLedger), said here already so a
	// `personad mcp` that just started may ask its first call again if its answer is lost.
	CallLedger bool `json:"call_ledger,omitempty"`
	// Disabled are the tools the owner's tool policy keeps from the conversation: a call of one says so. An older node
	// or `personad mcp` drops it, and the Manager still refuses the call.
	Disabled []string `json:"disabled,omitempty"`
}

// MCPSourceKey identifies one Manager-owned launch, including temporary discoveries.
type MCPSourceKey struct {
	SourceID   string `json:"source_id"`
	Generation string `json:"generation"`
}

type MCPSourceLaunch struct {
	ID           string            `json:"-"`
	Builtin      string            `json:"builtin,omitempty"`
	Command      []string          `json:"command,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	AllowedHosts []string          `json:"allowed_hosts,omitempty"`
	Script       string            `json:"script,omitempty"`
	ScriptSHA256 string            `json:"script_sha256,omitempty"`
	Args         []string          `json:"args,omitempty"`

	URL     string              `json:"url,omitempty"`
	Headers map[string][]string `json:"headers,omitempty"`
}

type MCPSourceDiscoverRequest struct {
	MCPSourceKey
	Inspect       string           `json:"inspect,omitempty"`
	Launch        *MCPSourceLaunch `json:"launch,omitempty"`
	DeadlineMS    int64            `json:"deadline_ms,omitempty"`
	IdleTimeoutMS int64            `json:"idle_timeout_ms,omitempty"`
}

type MCPSourceCallRequest struct {
	MCPSourceKey
	Tool       string          `json:"tool,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	DeadlineMS int64           `json:"deadline_ms,omitempty"`
	CallID     string          `json:"call_id"`
	Cancel     bool            `json:"cancel,omitempty"`
}

// Content is an MCP tool result content block.
type Content struct {
	Type     string `json:"type"` // text | image
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
}

type ToolResult struct {
	Content           []Content       `json:"content"`
	IsError           bool            `json:"is_error"`
	StructuredContent json.RawMessage `json:"structured_content,omitempty"`
	// ErrorKind is what kind of failure an error is, for a program to act on (personad tool's exit code), when the
	// hub, the node or the connector knows: one of the ToolError* below; empty is a plain failure, or an older hub's.
	ErrorKind string `json:"error_kind,omitempty"`
	// RetryAfter is how many seconds a rate limit lasts (ErrorKind rate_limited), when it is known.
	RetryAfter int `json:"retry_after,omitempty"`
	// SourceDeviceName and SourceDevicePlatform identify the connected phone that executed the call. The hub fills
	// them from that phone's registration and client hello; older hubs and queued receipts leave them absent.
	SourceDeviceName     string `json:"source_device_name,omitempty"`
	SourceDevicePlatform string `json:"source_device_platform,omitempty"`
	// CallLedger: the node answering keeps its calls by attempt id (node/mcpledger), so `personad mcp` may re-ask a call
	// whose answer was lost with the same attempt instead of failing it. Only on a node.sock answer.
	CallLedger bool `json:"call_ledger,omitempty"`
}

// The kinds of a tool's failure (ToolResult.ErrorKind), as personad tool's exit codes have them.
const (
	ToolErrorDeclined    = "declined"     // the user (or connector_gate) did not allow the write
	ToolErrorUnavailable = "unavailable"  // the node, the hub or the connector cannot be reached or is not signed in
	ToolErrorRateLimited = "rate_limited" // the connector waits out a rate limit (RetryAfter seconds)
)

func TextResult(text string, isErr bool) ToolResult {
	return ToolResult{Content: []Content{{Type: "text", Text: text}}, IsError: isErr}
}

// ErrorResult is a failure of a known kind (ToolError*), retryAfter seconds for a rate limit (0: not known).
func ErrorResult(kind, text string, retryAfter int) ToolResult {
	res := TextResult(text, true)
	res.ErrorKind, res.RetryAfter = kind, max(retryAfter, 0)
	return res
}
