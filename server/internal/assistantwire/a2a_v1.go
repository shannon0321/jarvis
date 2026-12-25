package assistantwire

// External A2A v1.0 (assistant/peera2a with internal/a2aengine): registering a standard A2A v1.0 agent (its card read
// with no credential, then approved by hash), its credentials by security scheme (write-only), the owner's review
// of a card that changed, a connection test, and the reverse pull-lease routes a private agent calls with a scoped
// credential holding a2a.lease:<peer_id> (extwire.A2ALeasePrefix).
const (
	A2AAttachRoute           = "POST /api/v1/a2a/connection-operations/{id}/attach"
	A2ADiscoverRoute         = "POST /api/v1/a2a/discover"
	A2APeerApproveRoute      = "POST /api/v1/a2a/peers/{id}/approve-card"
	A2APeerTestRoute         = "POST /api/v1/a2a/peers/{id}/test"
	A2ACredentialPutRoute    = "PUT /api/v1/a2a/peers/{id}/credentials/{scheme_id}"
	A2ACredentialDeleteRoute = "DELETE /api/v1/a2a/peers/{id}/credentials/{scheme_id}"
	A2ALeasePullRoute        = "POST /api/v1/a2a/lease/{peer_id}/pull"
	A2ALeaseRenewRoute       = "POST /api/v1/a2a/lease/tasks/{task_id}/renew"
	A2ALeaseReportRoute      = "POST /api/v1/a2a/lease/tasks/{task_id}/report"
)

func init() {
	Routes = append(Routes, A2AAttachRoute, A2ADiscoverRoute, A2APeerApproveRoute, A2APeerTestRoute, A2ACredentialPutRoute,
		A2ACredentialDeleteRoute, A2ALeasePullRoute, A2ALeaseRenewRoute, A2ALeaseReportRoute)
}
