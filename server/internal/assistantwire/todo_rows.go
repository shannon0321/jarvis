package assistantwire

const CapabilityTodoRows = "todo_rows_v1"

// CapabilityTodosRecent: pushed todo rows (proto.RowsTodo) carry only open tasks, tasks finished within 3 days, and
// open-goal trees; GET /api/v1/todos?q=... searches all tasks on demand. Clients without it keep the full list.
const CapabilityTodosRecent = "todos_recent_v1"

// CapabilityFeedWindow: GET /api/v1/assistant/conversations/{id}/feed honors order=desc, kinds, limit, slim=1, and
// dispatch lookup (todo_id, plan_id, agent).
const CapabilityFeedWindow = "feed_window_v1"

// TodoRows describes one manager's ordered membership. An absent base
// replaces the shard. Otherwise rows missing from Order have been removed.
type TodoRows struct {
	Manager  string   `json:"manager,omitempty"`
	Base     string   `json:"base,omitempty"`
	Revision string   `json:"revision"`
	Order    []string `json:"order"`
}
