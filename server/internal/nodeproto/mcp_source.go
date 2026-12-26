package nodeproto

const (
	MCPSourceBroker       = "node_mcp_broker_v1"
	MCPSourceLoopbackHTTP = "node_mcp_loopback_http_v1"

	MCPSourcePrefix   = "mcp.source."
	MCPSourceDiscover = MCPSourcePrefix + "discover_v1"
	MCPSourceCall     = MCPSourcePrefix + "call_v1"
	MCPSourceStop     = MCPSourcePrefix + "stop_v1"

	CodeMCPSourceClosed    = "mcp_source_closed"
	CodeMCPSourceModified  = "mcp_source_script_modified"
	CodeMCPSourceSchema    = "mcp_source_schema_changed"
	CodeMCPSourceAmbiguous = "mcp_source_ambiguous"
)

func init() { Announced = append(Announced, MCPSourceLoopbackHTTP) }
