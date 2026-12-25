package turnmodel

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/tokenuse"
)

var (
	shellWrapper = lazyre.New(`(?s)^(?:(?:/[^\s]+/)?(?:bash|sh|zsh))\s+-(?:lc|cl|c)\s+(.+)$`)
	shellSetup   = lazyre.New(`^(?:cd\s+(?:--\s+)?(?:'[^']+'|"[^"]+"|[^\s;&|]+)|(?:source|\.)\s+(?:'[^']*\.venv/bin/activate'|"[^"]*\.venv/bin/activate"|[^\s;&|]*\.venv/bin/activate))\s*&&\s*`)
)

func commandTitle(command string) string {
	text := strings.TrimSpace(command)
	if match := shellWrapper.FindStringSubmatch(text); len(match) > 0 {
		if body := match[1]; len(body) >= 2 && (body[0] == '\'' || body[0] == '"') && body[len(body)-1] == body[0] {
			text = body[1 : len(body)-1]
		}
	}
	for prefix := shellSetup.FindString(text); prefix != ""; prefix = shellSetup.FindString(text) {
		text = strings.TrimPrefix(text, prefix)
	}
	line, _, _ := strings.Cut(text, "\n")
	fields := strings.Fields(line)
	if len(fields) > 0 && (strings.ContainsAny(line, "'\";&|") || len(fields) > 5) {
		return fields[0]
	}
	return textfmt.Clip(textfmt.OneLine(line), 80)
}

// BackgroundCommandTitle prefers a human-readable description and ignores the old synthetic timeout label.
func BackgroundCommandTitle(description, command, id string) string {
	title := strings.TrimSpace(description)
	switch title {
	case "超时转到后台的命令", "Command moved to the background after a timeout": // i18n-ignore: legacy synthetic titles
		title = ""
	}
	if title == "" || title == strings.TrimSpace(command) {
		return cmp.Or(commandTitle(command), id)
	}
	return textfmt.Clip(textfmt.OneLine(title), 240)
}

// ApplyOverview fills the shared overview from a session’s normalized readings and task lifecycle.
func ApplyOverview(row *proto.Session) {
	var facets proto.SessionFacets
	if row.Facets != nil {
		facets = *row.Facets
	}
	context := proto.ContextTelemetry{}
	if facets.ContextTelemetry != nil {
		context = *facets.ContextTelemetry
	}
	if meter := facets.Context; meter != nil {
		context.InputTokens = cmp.Or(context.InputTokens, meter.InputTokens)
		context.CachedInputTokens = cmp.Or(context.CachedInputTokens, meter.CacheReadTokens)
		context.OutputTokens = cmp.Or(context.OutputTokens, meter.OutputTokens)
		if context.UsedTokens == nil && meter.Source != proto.ContextSourceEstimated && meter.Used > 0 {
			context.UsedTokens = proto.Int64(meter.Used)
		}
		if meter.Source != proto.ContextSourceEstimated {
			context.ContextWindow = cmp.Or(context.ContextWindow, meter.Window)
		}
		if meter.Source == proto.ContextSourceReported && (facets.ContextTelemetry == nil || meter.AutoCompactAt != meter.Window) {
			context.CompactThresholdTokens = cmp.Or(context.CompactThresholdTokens, meter.AutoCompactAt)
		}
	}
	if context.UsedTokens == nil && row.ContextTokens > 0 {
		context.UsedTokens = proto.Int64(int64(row.ContextTokens))
	}
	context.ContextWindow = cmp.Or(context.ContextWindow, int64(row.ContextWindow))
	if breakdown := row.ContextBreakdown(); context.CompactThresholdTokens == 0 && breakdown != nil && breakdown.AutoCompactThreshold != nil {
		context.CompactThresholdTokens = int64(*breakdown.AutoCompactThreshold)
	}
	if exact := row.ContextBreakdown(); exact != nil && exact.Source == proto.ContextBreakdownExact && len(context.Segments) == 0 {
		for _, part := range []struct {
			key   string
			count *int
		}{
			{"system_prompt", exact.SystemAndRules}, {"tool_definitions", exact.ToolsAndMCP},
			{"messages", exact.Conversation}, {"tool_outputs", exact.ToolOutputs},
		} {
			if part.count != nil && *part.count >= 0 {
				context.Segments = append(context.Segments, proto.ContextSegment{Key: part.key, LabelKind: part.key, Tokens: int64(*part.count), Exact: true})
			}
		}
	}
	facets.ContextTelemetry = nil
	if context.UsedTokens != nil || context.ContextWindow > 0 || context.CompactThresholdTokens > 0 || context.InputTokens != nil || context.CachedInputTokens != nil ||
		context.CacheWriteTokens != nil || context.OutputTokens != nil || context.ReasoningTokens != nil || len(context.Segments) != 0 {
		facets.ContextTelemetry = &context
	}

	// These rows have already been classified by native lifecycle evidence at each adapter.
	known := make(map[string]bool)
	items := make([]proto.BackgroundTaskItem, 0, len(row.Background)+len(row.BackgroundEnded())+len(row.Subagents))
	if facets.BackgroundTasks != nil {
		items = append(items, facets.BackgroundTasks.Items...)
		for _, task := range items {
			known[task.ID] = true
		}
	}
	for _, task := range row.Background {
		if item, ok := overviewTask(task, true); ok && !known[task.ID] {
			items = append(items, item)
			known[task.ID] = true
		}
	}
	for _, task := range slices.Backward(row.BackgroundEnded()) {
		if item, ok := overviewTask(task, false); ok && !known[task.ID] {
			items = append(items, item)
			known[task.ID] = true
		}
	}
	for _, child := range row.Subagents {
		if !child.Background || child.ID == "" || known[child.ID] {
			continue
		}
		item := proto.BackgroundTaskItem{
			ID: child.ID, Kind: proto.BackgroundTaskKindSubagent, Title: cmp.Or(child.Description, child.Type, child.ID),
			Status: overviewStatus(child.Status, child.Running), StartedAt: child.StartedAt,
		}
		item.DurationMs = taskDuration(child.StartedAt, child.UpdatedAt, child.Running)
		items = append(items, item)
	}
	facets.BackgroundTasks = &proto.BackgroundTaskSnapshot{Items: items}
	row.Facets = &facets
}

func overviewTask(task proto.BackgroundTask, running bool) (proto.BackgroundTaskItem, bool) {
	var kind string
	switch task.Kind {
	case proto.TaskKindShell:
		kind = cmp.Or(task.BackgroundKind, proto.BackgroundTaskKindAsyncCommand)
	case proto.TaskKindAgent:
		kind = proto.BackgroundTaskKindSubagent
	default:
		return proto.BackgroundTaskItem{}, false
	}
	if task.ID == "" {
		return proto.BackgroundTaskItem{}, false
	}
	title := cmp.Or(task.Description, task.ID)
	if task.Kind == proto.TaskKindShell {
		title = BackgroundCommandTitle(task.Description, task.Command, task.ID)
	}
	item := proto.BackgroundTaskItem{
		ID: task.ID, Kind: kind, Title: title, DetailCommand: task.Command,
		Status: overviewStatus(task.Status, running), StartedAt: task.StartedAt, CanStop: running && task.CanStop,
	}
	if task.EndedAt != nil {
		item.DurationMs = taskDuration(task.StartedAt, *task.EndedAt, running)
	}
	return item, true
}

func overviewStatus(status string, running bool) string {
	if running {
		return proto.BackgroundTaskStatusRunning
	}
	switch status {
	case "failed", "errored":
		return proto.BackgroundTaskStatusFailed
	case "cancelled", "canceled", "killed", "stopped", "interrupted", "shutdown":
		return proto.BackgroundTaskStatusStopped
	default:
		return proto.BackgroundTaskStatusCompleted
	}
}

func taskDuration(start, end time.Time, running bool) *int64 {
	if running || start.IsZero() || !end.After(start) {
		return nil
	}
	return proto.Int64(end.Sub(start).Milliseconds())
}

// ApplyContextRequest fills the request fields of a session from its transcript.
func ApplyContextRequest(row *proto.Session, request *proto.ContextTelemetry, window, threshold int) {
	if request == nil && window <= 0 && threshold <= 0 {
		return
	}
	var facets proto.SessionFacets
	if row.Facets != nil {
		facets = *row.Facets
	}
	if facets.ContextTelemetry == nil {
		var reading proto.ContextTelemetry
		if request != nil {
			reading = *request
		}
		reading.ContextWindow, reading.CompactThresholdTokens = int64(window), int64(threshold)
		facets.ContextTelemetry, row.Facets = &reading, &facets
	}
}

// ApplyContextLimit says where the conversation of a row with a reading is full, on copies: rows share their facets.
func ApplyContextLimit(row *proto.Session, limit int) {
	facets, reading := *row.Facets, *row.Facets.ContextTelemetry
	reading.LimitTokens = int64(limit)
	facets.ContextTelemetry, row.Facets = &reading, &facets
}

// FillBreakdownDerived fills free space and the known compaction threshold.
func FillBreakdownDerived(s *proto.Session, existing *proto.ContextBreakdown, autoCompact int) {
	if s == nil || existing == nil {
		return
	}
	cp := existing.Clone()
	if cp.Free == nil && s.ContextWindow > 0 && s.ContextTokens > 0 {
		cp.Free = proto.Int(max(int(s.ContextWindow)-int(s.ContextTokens), 0))
	}
	if cp.AutoCompactThreshold == nil && autoCompact > 0 {
		if s.ContextWindow > 0 && autoCompact > int(s.ContextWindow) {
			autoCompact = int(s.ContextWindow)
		}
		cp.AutoCompactThreshold = proto.Int(autoCompact)
	}
	s.SetContextBreakdown(cp)
}

// ApplyLegacyOverview normalizes readings from nodes that have yet to publish overview facets.
func ApplyLegacyOverview(row *proto.Session) {
	if row.Facets != nil && row.Facets.ContextTelemetry != nil && row.Facets.BackgroundTasks != nil {
		return
	}
	if row.ContextTokens > 0 || row.ContextWindow > 0 || len(row.Background) != 0 || len(row.BackgroundEnded()) != 0 ||
		row.Facets != nil && row.Facets.Context != nil {
		ApplyOverview(row)
	}
}

// ContextRequest converts normalized native request counters without mixing in session totals.
func ContextRequest(usage tokenuse.Tokens, reasoning bool) *proto.ContextTelemetry {
	reading := &proto.ContextTelemetry{
		InputTokens: proto.Int64(usage.Input), CachedInputTokens: proto.Int64(usage.CacheRead),
		CacheWriteTokens: proto.Int64(usage.CacheWrite), OutputTokens: proto.Int64(usage.Output),
	}
	if reasoning {
		reading.ReasoningTokens = proto.Int64(usage.Reasoning)
	}
	return reading
}
