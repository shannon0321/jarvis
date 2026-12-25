package assistantwire

const (
	// A Manager announces this capability only while it exposes the endpoint.
	CapabilityKnowledgeMCP = "knowledge_mcp.v1"
	KnowledgeMCPMaxBody    = 1 << 20
	KnowledgeMCPPath       = "/api/v1/assistant/mcp/knowledge"
	KnowledgeMCPPost       = "POST " + KnowledgeMCPPath
	KnowledgeMCPGet        = "GET " + KnowledgeMCPPath
	KnowledgeStoreGet      = "GET /api/v1/assistant/knowledge/store"
	KnowledgeStorePut      = "PUT /api/v1/assistant/knowledge/store"
	// KnowledgeSearchOutcomeHeader carries a hit count or a fixed error reason to the Hub.
	KnowledgeSearchOutcomeHeader = "X-Persona-Knowledge-Search-Outcome"
)

func init() {
	Routes = append(Routes, KnowledgeStoreGet, KnowledgeStorePut, KnowledgeMCPPost, KnowledgeMCPGet)
}

type KnowledgeStoreConfig struct {
	Mode       string `json:"mode"`
	Checkout   string `json:"checkout,omitempty"`
	RemoteName string `json:"remote_name,omitempty"`
	RemoteURL  string `json:"remote_url,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Revision   string `json:"revision"`
}

type KnowledgeStoreStatus struct {
	Mode      string `json:"mode"`
	Mounted   bool   `json:"mounted"`
	GitRepo   bool   `json:"git_repo"`
	Branch    string `json:"branch"`
	Sync      string `json:"sync"`
	Documents int    `json:"documents"`
	Chunks    int    `json:"chunks"`
	Revision  string `json:"revision"`
}
