package claude

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

var overviewControlVersion = [3]int{2, 1, 330}

type contextInventory struct {
	count int64
	names []string
}

func (i *contextInventory) add(name string) {
	i.count++
	// Keep the live snapshot small even when a server registers hundreds of tools.
	if len(i.names) < 50 && name != "" {
		i.names = append(i.names, name)
	}
}

type contextUsage struct {
	Window           int64 `json:"maxTokens"`
	CompactAt        int64 `json:"autoCompactThreshold"`
	CompactionActive bool  `json:"isAutoCompactEnabled"`
	MCPTools         []struct {
		Name   string `json:"name"`
		Loaded *bool  `json:"isLoaded"`
	} `json:"mcpTools"`
	MemoryFiles []struct {
		Path string `json:"path"`
	} `json:"memoryFiles"`
	Skills *struct {
		Included    int64 `json:"includedSkills"`
		Frontmatter []struct {
			Name string `json:"name"`
		} `json:"skillFrontmatter"`
	} `json:"skills"`
	Categories []struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Tokens int64  `json:"tokens"`
	} `json:"categories"`
}

func (u contextUsage) apply(t *proto.ContextTelemetry) {
	if u.Window > 0 {
		t.ContextWindow = u.Window
	}
	t.CompactThresholdTokens = 0
	if u.CompactionActive {
		t.CompactThresholdTokens = u.CompactAt
	}
	inventory := map[string]*contextInventory{
		"mcp_tools": {}, "mcp_tools_deferred": {}, "memory_files": {}, "skills": {},
	}
	for _, tool := range u.MCPTools {
		category := "mcp_tools"
		if tool.Loaded != nil && !*tool.Loaded {
			category = "mcp_tools_deferred"
		}
		inventory[category].add(tool.Name)
	}
	for _, file := range u.MemoryFiles {
		inventory["memory_files"].add(path.Base(strings.ReplaceAll(file.Path, `\`, "/")))
	}
	if u.Skills != nil {
		for _, skill := range u.Skills.Frontmatter {
			inventory["skills"].add(skill.Name)
		}
		inventory["skills"].count = max(inventory["skills"].count, u.Skills.Included)
	}

	t.Segments = nil
	for _, part := range u.Categories {
		id := part.ID
		switch id {
		case "system_prompt", "system_tools", "mcp_tools", "mcp_instructions", "memory_files", "messages", "skills",
			"custom_agents", "mcp_tools_deferred", "system_tools_deferred", "autocompact_buffer", "compact_buffer", "free_space":
		default:
			continue
		}
		switch part.Kind {
		case "used", "free", "buffer", "deferred":
		default:
			continue
		}
		detail := inventory[id]
		if part.Tokens < 0 || (part.Tokens == 0 && (detail == nil || detail.count == 0)) {
			continue
		}
		// Categories describe a local diagnostic estimate. Provider usage stays independent.
		segment := proto.ContextSegment{Key: id, LabelKind: id, Tokens: part.Tokens, Allocation: part.Kind}
		if detail != nil && detail.count > 0 {
			segment.ItemCount = proto.Int64(detail.count)
			segment.Items = detail.names
		}
		t.Segments = append(t.Segments, segment)
	}
}

func (c *connection) sampleOverview(s *session, w *worker, meter *proto.ContextMeter) {
	raw, err := w.control(c.ctx, c.cfg.ControlTimeout, map[string]any{"subtype": "get_context_usage", "detail": "summary"})
	var native contextUsage
	if err != nil || json.Unmarshal(raw, &native) != nil {
		return
	}
	s.mu.Lock()
	if s.worker != w || s.turn != "" || s.row.Facets == nil || s.row.Facets.Context != meter {
		s.mu.Unlock()
		return
	}
	s.setFacets(func(f *proto.SessionFacets) {
		telemetry := proto.ContextTelemetry{
			ContextWindow: meter.Window, InputTokens: meter.InputTokens, OutputTokens: meter.OutputTokens,
			CachedInputTokens: meter.CacheReadTokens,
		}
		if meter.Used > 0 {
			telemetry.UsedTokens = proto.Int64(meter.Used)
		}
		if f.ContextTelemetry != nil {
			telemetry.CacheWriteTokens = f.ContextTelemetry.CacheWriteTokens
		}
		if w.limits.ContextWindow > 0 {
			native.Window = int64(w.limits.ContextWindow)
			native.CompactAt = max(0, min(native.CompactAt, native.Window-int64(w.limits.MaxOutputTokens)))
		}
		native.apply(&telemetry)
		f.ContextTelemetry = &telemetry
	})
	s.mu.Unlock()
	c.publish()
}
