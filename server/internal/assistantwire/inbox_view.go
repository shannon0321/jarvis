package assistantwire

// The owner's Inbox view (assistant/inboxview): the ingested items listed by state (open, handled, archived), one
// opened, marked or filed. Relayed to the manager with the other Inbox routes.
const (
	InboxItemsRoute     = "GET /api/v1/inbox/items"
	InboxItemRoute      = "GET /api/v1/inbox/items/{id}"
	InboxItemStateRoute = "POST /api/v1/inbox/items/{id}/state"
	InboxItemMarkRoute  = "POST /api/v1/inbox/items/{id}/mark"
)

func init() {
	InboxRoutes = append(InboxRoutes, InboxItemsRoute, InboxItemRoute, InboxItemStateRoute, InboxItemMarkRoute)
}
