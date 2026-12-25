package appserver

import (
	"cmp"
	"encoding/json"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// Overview holds immutable snapshots for a discovered app-server thread.
type Overview struct {
	context *proto.ContextTelemetry
	running []proto.BackgroundTask
	ended   []proto.BackgroundTask
}

func (o *Overview) Observe(event Event, at time.Time) bool {
	switch event.Kind {
	case TokenUsageUpdated:
		reading := event.TokenUsage.Reading()
		o.context = &reading
		return true
	case ThreadCompacted, ThreadReverted:
		o.context = nil
		return true
	case ItemCompleted:
		return o.commandCompleted(event.Item, at)
	case CommandLifecycle:
		return o.commandCompleted(EventItem{Type: "terminalInteraction", Raw: event.Command}, at)
	default:
		return false
	}
}

func (o *Overview) commandCompleted(item EventItem, at time.Time) bool {
	if item.Type != "commandExecution" && item.Type != "terminalInteraction" {
		return false
	}
	var native struct {
		Command     string `json:"command"`
		Description string `json:"description"`
		ToolSummary string `json:"toolSummary"`
		ProcessID   string `json:"processId"`
		Handle      string `json:"processHandle"`
		Status      string `json:"status"`
		ExitCode    *int   `json:"exitCode"`
		Background  bool   `json:"background"`
	}
	if json.Unmarshal(item.Raw, &native) != nil {
		return false
	}
	id := cmp.Or(native.ProcessID, native.Handle, item.ID)
	if id == "" {
		return false
	}
	index := slices.IndexFunc(o.running, func(task proto.BackgroundTask) bool { return task.ID == id })
	background := native.Status == "backgrounded" || native.ExitCode == nil && (native.Background ||
		item.Type == "commandExecution" && native.ProcessID != "" && native.Status == "completed")
	if background {
		if index >= 0 {
			return false
		}
		o.running = append(slices.Clone(o.running), proto.BackgroundTask{ID: id, Kind: proto.TaskKindShell,
			Command: native.Command, Description: cmp.Or(native.Description, native.ToolSummary), StartedAt: at})
		_, o.ended = turnmodel.ForgetBackground(nil, o.ended, id)
		return true
	}
	if index < 0 || native.ExitCode == nil && (native.Status == "" || native.Status == "inProgress") {
		return false
	}
	status := turnmodel.CommandExitStatus(native.ExitCode)
	switch {
	case native.Status == "failed":
		status = proto.TaskStatusFailed
	case native.Status == "declined" || native.Status == "cancelled" || native.Status == "interrupted" || native.Status == "stopped":
		status = proto.TaskStatusCancelled
	}
	o.running, o.ended = turnmodel.FinishBackground(o.running, slices.Clone(o.ended), id, status, native.ExitCode, "", at)
	return true
}

func (o Overview) Apply(row *proto.Session) {
	if o.context != nil {
		context := *o.context
		var facets proto.SessionFacets
		if row.Facets != nil {
			facets = *row.Facets
			if request := facets.ContextTelemetry; request != nil {
				context.ContextWindow = cmp.Or(context.ContextWindow, request.ContextWindow)
				context.CompactThresholdTokens = request.CompactThresholdTokens
			}
		}
		if context.UsedTokens != nil {
			row.ContextTokens = proto.Tokens32(int(*context.UsedTokens))
		}
		if context.ContextWindow > 0 {
			row.ContextWindow = proto.Tokens32(int(context.ContextWindow))
		}
		facets.ContextTelemetry, row.Facets = &context, &facets
	}
	known := func(id string) bool {
		matches := func(task proto.BackgroundTask) bool { return task.ID == id }
		return slices.ContainsFunc(o.running, matches) || slices.ContainsFunc(o.ended, matches)
	}
	if len(o.running)+len(o.ended) > 0 {
		row.Background = append(slices.DeleteFunc(slices.Clone(row.Background), func(task proto.BackgroundTask) bool { return known(task.ID) }), o.running...)
		row.SetBackgroundEnded(append(slices.DeleteFunc(slices.Clone(row.BackgroundEnded()), func(task proto.BackgroundTask) bool { return known(task.ID) }), o.ended...))
		row.BackgroundWorking = len(row.Background) > 0
	}
}
