package assistant

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// settingsPrefixStore reads every raw setting under prefix. Model migrations require the complete set, including
// records whose purpose is not in the current extension catalog.
type settingsPrefixStore interface {
	SettingsPrefix(ctx context.Context, prefix string) (map[string]json.RawMessage, error)
}

// Store is where the assistant keeps its state: the hub's Postgres (internal/db), the same settings keys as before
// (assistant.titles, assistant.archived, assistant.relay, assistant.tasks, assistant.runs) and the same
// tables (task_plans, assistant_feed), so nothing is migrated. Only the assistant reads and writes them.
type Store interface {
	agentNameStore
	todoStageStore
	todoAcceptanceStore

	// Setting reads key into out; false when it was never written.
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error

	// The plans the assistant handed the user (task_plan).
	CreateTaskPlanWithTodos(ctx context.Context, p managerstore.TaskPlanRow, tree managerstore.TaskPlanTree) error
	TaskPlan(ctx context.Context, id string) (*managerstore.TaskPlanRow, error) // managerstore.ErrTaskPlanNotFound
	// TaskPlansByID reads the plans with ids in one query; an id with no plan is left out.
	TaskPlansByID(ctx context.Context, ids []string) ([]managerstore.TaskPlanRow, error)
	TaskPlans(ctx context.Context, conversation string) ([]managerstore.TaskPlanRow, error)
	// UpdateTaskPlan moves plan id from state from to to with tasks; false when it was not in from.
	UpdateTaskPlan(ctx context.Context, id, from, to string, tasks json.RawMessage, at time.Time) (bool, error)

	// A conversation's feed: what the assistant put into it besides the transcript.
	AppendFeed(ctx context.Context, f managerstore.FeedRow) error
	Feed(ctx context.Context, conversation string, since time.Time, limit int) ([]managerstore.FeedRow, error)
	// FeedItem is one item by its id; nil when there is none.
	FeedItem(ctx context.Context, id string) (*managerstore.FeedRow, error)
	// FeedByRef lists the items of kinds about ref in every conversation, newest first, at most limit: a to-do's
	// history. It refuses message cards (managerstore.ErrFeedByRefMessage).
	FeedByRef(ctx context.Context, ref string, kinds []string, limit int) ([]managerstore.FeedRow, error)
}
