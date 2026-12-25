package assistantwire

// External decisions (assistant/decisions): a source raises, refreshes and withdraws them with a scoped credential
// (decisions.write); the owner lists them and resolves one or several at once; the conversation acting on one reads it
// and reports back with DecisionTools.
const (
	DecisionUpsertRoute   = "PUT /api/v1/decisions/{source}/{dedupe_key}"
	DecisionWithdrawRoute = "POST /api/v1/decisions/{source}/{dedupe_key}/withdraw"
	DecisionsListRoute    = "GET /api/v1/decisions"
	DecisionGetRoute      = "GET /api/v1/decisions/{id}"
	DecisionResolveRoute  = "POST /api/v1/decisions/{id}/resolve"
	DecisionClarifyRoute  = "POST /api/v1/decisions/{id}/clarify"
	DecisionBatchRoute    = "POST /api/v1/decisions/batch-resolve"
)

// DecisionTools are the tools of a conversation acting on a decision the owner resolved.
var DecisionTools = []string{"decision_get", "decision_complete"}

// DecisionRequestTools are the assistant's tools that queue a question for the owner without waiting on it.
var DecisionRequestTools = []string{"decision_request"}

func init() {
	Routes = append(Routes, DecisionUpsertRoute, DecisionWithdrawRoute, DecisionsListRoute, DecisionGetRoute,
		DecisionResolveRoute, DecisionClarifyRoute, DecisionBatchRoute)
}
