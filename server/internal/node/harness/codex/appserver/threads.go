package appserver

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
)

func (c *Wire) LoadedThreads(ctx context.Context) ([]string, error) {
	var ids []string
	cursor := ""
	seen := map[string]bool{}
	for {
		var page struct {
			Data       []string `json:"data"`
			NextCursor *string  `json:"nextCursor"`
		}
		p := map[string]any{"limit": 100}
		if cursor != "" {
			p["cursor"] = cursor
		}
		if err := c.Call(ctx, "thread/loaded/list", p, &page); err != nil {
			return nil, err
		}
		ids = append(ids, page.Data...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
		if seen[cursor] {
			return nil, errors.New("app-server 返回重复的分页游标")
		}
		seen[cursor] = true
	}
	return ids, nil
}

type Thread struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Model          string          `json:"model"`
	Effort         string          `json:"reasoningEffort"` // configured now; null (unset) reads as ""
	Preview        string          `json:"preview"`
	Cwd            string          `json:"cwd"`
	Path           string          `json:"path"`
	ParentThreadID string          `json:"parentThreadId"`
	Ephemeral      bool            `json:"ephemeral"`
	Source         json.RawMessage `json:"source"`
	Status         struct {
		Type        string   `json:"type"`
		ActiveFlags []string `json:"activeFlags"`
	} `json:"status"`
	Turns []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"turns"`
}

// TitleInput keeps the native name and preview separate until the row has its rollout.
func (t Thread) TitleInput() codex.ThreadTitle {
	return codex.ThreadTitle{Name: t.Name, Preview: t.Preview}
}

// IsSubagent also recognizes a native subAgent source with no parent ID.
func (t *Thread) IsSubagent() bool {
	if t.ParentThreadID != "" {
		return true
	}
	var source struct {
		SubAgent json.RawMessage `json:"subAgent"`
	}
	if json.Unmarshal(t.Source, &source) == nil {
		return len(source.SubAgent) > 0
	}
	var kind string
	return json.Unmarshal(t.Source, &kind) == nil && kind == "subAgent"
}

// ReadThread returns the native session metadata without loading its turns.
func (c *Wire) ReadThread(ctx context.Context, id string) (Thread, error) {
	var reply struct {
		Thread Thread `json:"thread"`
	}
	err := c.Call(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": false}, &reply)
	return reply.Thread, err
}
