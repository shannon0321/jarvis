package codex

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sqlitecli"
)

type GoalCache struct {
	mu     sync.Mutex
	byHome map[string]GoalSnapshot
}

type GoalSnapshot struct {
	at, checkedAt time.Time
	stamp         string
	goals         map[string]proto.GoalInfo
}

// The Codex CLI writes native goal-tool updates to goals_1.sqlite even when
// the rollout still has only the original thread_goal_updated event.
func (c *GoalCache) Read(ctx context.Context, home string, now time.Time, query func(context.Context, string) (map[string]proto.GoalInfo, error)) GoalSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	cached := c.byHome[home]
	if now.Sub(cached.at) < NativeDBRefresh {
		return cached
	}
	db := filepath.Join(home, "goals_1.sqlite")
	stamp := filemeta.Stamp(db)
	if stamp == "-;" {
		cached = GoalSnapshot{at: now}
	} else {
		stamp += filemeta.Stamp(db + "-wal")
		if stamp == cached.stamp {
			cached.checkedAt = now
		} else {
			if goals, err := query(ctx, db); err == nil {
				cached.goals, cached.stamp = goals, stamp
				cached.checkedAt = now
			}
		}
		cached.at = now
	}
	if c.byHome == nil {
		c.byHome = map[string]GoalSnapshot{}
	}
	c.byHome[home] = cached
	return cached
}

func ReadGoals(ctx context.Context, db string) (map[string]proto.GoalInfo, error) {
	const q = `SELECT thread_id, substr(objective, 1, 16384) AS objective, status, tokens_used,
		token_budget, time_used_seconds, updated_at_ms FROM thread_goals`
	var rows []struct {
		Thread      string `json:"thread_id"`
		Objective   string `json:"objective"`
		Status      string `json:"status"`
		TokensUsed  int    `json:"tokens_used"`
		TokenBudget int    `json:"token_budget"`
		Seconds     int    `json:"time_used_seconds"`
		UpdatedMS   int64  `json:"updated_at_ms"`
	}
	if err := sqlitecli.Query(ctx, db, q, &rows); err != nil {
		return nil, err
	}
	goals := make(map[string]proto.GoalInfo, len(rows))
	for _, r := range rows {
		goals[r.Thread] = proto.GoalInfo{Objective: r.Objective, Status: r.Status, TokensUsed: r.TokensUsed,
			TokenBudget: r.TokenBudget, Seconds: r.Seconds, UpdatedAt: time.UnixMilli(r.UpdatedMS).UTC()}
	}
	return goals, nil
}

// Goal projects the newest observed value and clears it only after a completed
// database read observes its absence.
func (s GoalSnapshot) Goal(thread string, current *proto.GoalInfo) *proto.GoalInfo {
	if goal, ok := s.goals[thread]; ok {
		if current == nil || !goal.UpdatedAt.Before(current.UpdatedAt) {
			return &goal
		}
	} else if current != nil && current.UpdatedAt.Before(s.checkedAt) {
		return nil
	}
	return current
}
