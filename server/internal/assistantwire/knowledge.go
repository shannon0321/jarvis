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
	KnowledgeRulesGet      = "GET /api/v1/assistant/knowledge/rules"
	KnowledgeRulesPost     = "POST /api/v1/assistant/knowledge/rules"
	KnowledgePageGet       = "GET /api/v1/assistant/knowledge/page"
	// KnowledgeSearchOutcomeHeader carries a hit count or a fixed error reason to the Hub.
	KnowledgeSearchOutcomeHeader = "X-Persona-Knowledge-Search-Outcome"
)

func init() {
	Routes = append(Routes, KnowledgeStoreGet, KnowledgeStorePut, KnowledgeMCPPost, KnowledgeMCPGet, KnowledgeRulesGet,
		KnowledgeRulesPost, KnowledgePageGet)
}

// KnowledgeRule is one of the owner's standing rules as Settings shows it: the sentence, its scope (global,
// dispatch or repo:<id>) and since when, and the owner's words or answers behind it.
type KnowledgeRule struct {
	Page     string   `json:"page"`
	Rule     string   `json:"rule"`
	Scope    string   `json:"applies_to"`
	Since    string   `json:"since,omitempty"`
	Until    string   `json:"until,omitempty"`
	Quotes   []string `json:"quotes,omitempty"`
	Disputed []string `json:"disputed,omitempty"`
}

// KnowledgeRules are the owner's rules: those in force, and those they ended or whose date passed, which can be
// restored. A replaced rule is in neither.
type KnowledgeRules struct {
	Rules           []KnowledgeRule `json:"rules"`
	Ended           []KnowledgeRule `json:"ended"`
	ClearedDisputed []string        `json:"cleared_disputed,omitempty"`
}

// The operations of KnowledgeRulesPost.
const (
	KnowledgeRuleEnd            = "end"             // Page
	KnowledgeRuleRestore        = "restore"         // Page
	KnowledgeRuleUndo           = "undo"            // Line: the main conversation's line about a change
	KnowledgeRuleClearDispute   = "clear_dispute"   // Page
	KnowledgeRuleRestoreDispute = "restore_dispute" // Page, Disputed
)

// KnowledgeRuleRequest changes a rule as the owner does in the app; the answer is the rules after it.
type KnowledgeRuleRequest struct {
	Op       string   `json:"op"`
	Page     string   `json:"page,omitempty"`
	Line     string   `json:"line,omitempty"`
	Disputed []string `json:"disputed,omitempty"`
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

// KnowledgePage is one knowledge page as the app reader displays it, addressed by its logical ref.
type KnowledgePage struct {
	Ref           string `json:"ref"`
	Title         string `json:"title"`
	Summary       string `json:"summary,omitempty"`
	Domain        string `json:"domain,omitempty"`
	Category      string `json:"category,omitempty"`
	Kind          string `json:"kind,omitempty"`
	LastConfirmed string `json:"last_confirmed,omitempty"`
	Text          string `json:"text"`
}
