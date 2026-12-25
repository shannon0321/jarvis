package assistantwire

// Entity reference resolution (assistant/references): read-only batch lookup for
// main-chat inline references (to-dos, agents, decisions, and plans), covering
// cross-machine short prefixes, archived/offline sessions, and historical items.
const (
	ReferencesResolveRoute = "POST /api/v1/assistant/references/resolve"

	ReferenceKindTodo     = "todo"
	ReferenceKindAgent    = "agent"
	ReferenceKindDecision = "decision"
	ReferenceKindPlan     = "plan"

	ReferenceStatusUnique    = "unique"
	ReferenceStatusAmbiguous = "ambiguous"
	ReferenceStatusNotFound  = "not_found"
)

// ReferenceQuery requests resolution of one inline reference token.
type ReferenceQuery struct {
	Kind    string `json:"kind"`
	Raw     string `json:"raw"`
	Machine string `json:"machine,omitempty"`
}

// ReferencesResolveRequest is the body of ReferencesResolveRoute.
type ReferencesResolveRequest struct {
	Items []ReferenceQuery `json:"items"`
}

// ReferenceCandidate is one resolved target returned by ReferencesResolveRoute.
type ReferenceCandidate struct {
	Kind           string   `json:"kind"`
	ID             string   `json:"id"`
	MachineID      string   `json:"machine_id,omitempty"`
	MachineName    string   `json:"machine_name,omitempty"`
	Title          string   `json:"title,omitempty"`
	Status         string   `json:"status,omitempty"`
	Archived       bool     `json:"archived,omitempty"`
	Offline        bool     `json:"offline,omitempty"`
	Done           bool     `json:"done,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	TodoID         string   `json:"todo_id,omitempty"`
	TodoIDs        []string `json:"todo_ids,omitempty"`
	UpdatedAt      string   `json:"updated_at,omitempty"`
}

// ReferenceResult is the resolution outcome for one requested reference.
// Complete is false whenever any relevant source (machine, archive, store) was
// offline, unavailable, or truncated; a single prefix/cross-source match under
// incomplete coverage is reported as ambiguous rather than unique.
type ReferenceResult struct {
	Kind       string               `json:"kind"`
	Raw        string               `json:"raw"`
	Machine    string               `json:"machine,omitempty"`
	Status     string               `json:"status"`
	Complete   bool                 `json:"complete"`
	Match      *ReferenceCandidate  `json:"match,omitempty"`
	Candidates []ReferenceCandidate `json:"candidates,omitempty"`
}

// ReferencesResolveResponse is the response of ReferencesResolveRoute.
type ReferencesResolveResponse struct {
	Results []ReferenceResult `json:"results"`
}

func init() {
	Routes = append(Routes, ReferencesResolveRoute)
}
