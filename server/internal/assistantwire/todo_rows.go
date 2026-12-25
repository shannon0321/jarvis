package assistantwire

const CapabilityTodoRows = "todo_rows_v1"

// TodoRows describes one manager's ordered membership. An absent base
// replaces the shard. Otherwise rows missing from Order have been removed.
type TodoRows struct {
	Manager  string   `json:"manager,omitempty"`
	Base     string   `json:"base,omitempty"`
	Revision string   `json:"revision"`
	Order    []string `json:"order"`
}
