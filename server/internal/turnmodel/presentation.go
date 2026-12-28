package turnmodel

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Snapshot) observePresentation(item proto.Item, agents, artifacts map[string]int) {
	f := item.Facets
	if child := f.Subagent; child != nil && child.ID != "" {
		index, found := agents[child.ID]
		if !found {
			index = len(s.Subagents)
			agents[child.ID] = index
			s.Subagents = append(s.Subagents, proto.Subagent{ID: child.ID, StartedAt: item.TS})
		}
		a := &s.Subagents[index]
		if child.SessionID != "" {
			a.SessionID = child.SessionID
		}
		if child.Name != "" {
			a.Description = child.Name
		}
		if child.AgentType != "" {
			a.Type = child.AgentType
		}
		if child.Model != "" {
			a.Model = child.Model
		}
		if child.Relation == proto.SubagentRelationSpawn && item.ToolUseID != "" {
			a.ToolUseID = item.ToolUseID
		}
		status := child.Status
		if status == "" {
			switch child.Relation {
			case proto.SubagentRelationSpawn:
				status = proto.SubagentStatusRunning
			case proto.SubagentRelationResult:
				status = proto.SubagentStatusCompleted
			case proto.SubagentRelationCancel:
				status = proto.SubagentStatusCancelled
			}
		}
		if status != "" {
			a.Status = status
			a.Running = status == proto.SubagentStatusStarting || status == proto.SubagentStatusRunning || status == proto.SubagentStatusWaiting
		}
		a.UpdatedAt = item.TS
	}
	if artifact := f.Artifact; artifact != nil && artifact.ID != "" && item.Kind != proto.KindToolUse {
		index, found := artifacts[artifact.ID]
		if found {
			s.Artifacts[index] = *artifact
		} else {
			artifacts[artifact.ID] = len(s.Artifacts)
			s.Artifacts = append(s.Artifacts, *artifact)
		}
	}
	if f.Progress != nil {
		s.Progress = &proto.SessionProgress{Phase: f.Progress.Phase, Title: f.Progress.Title, At: item.TS}
	}
	if f.TurnID != "" {
		if s.Turn == nil || s.Turn.ID != f.TurnID {
			s.Turn = &proto.TurnState{ID: f.TurnID, Open: true, StartedAt: item.TS}
		}
		if item.Kind == proto.KindTurnDuration || f.Notice != nil && f.Notice.Code == proto.NoticeCodeInterrupted {
			s.Turn.Open = false
		}
	}
}

// ApplyPlan writes the current checklist from a selective transcript scan.
func (s Snapshot) ApplyPlan(row *proto.Session) {
	if s.PlanEntries == nil {
		return
	}
	var facets proto.SessionFacets
	if row.Facets != nil {
		facets = *row.Facets
	}
	row.Plan = s.Plan
	facets.Plan = &proto.SessionPlan{Entries: s.PlanEntries[:min(len(s.PlanEntries), 50)], At: s.Plan.At}
	row.Facets = &facets
}

// Apply writes the available transcript facets and the corresponding legacy session fields.
func (s Snapshot) ApplyTimers(row *proto.Session) {
	if s.timersSeen {
		facets := proto.SessionFacets{}
		if row.Facets != nil {
			facets = *row.Facets
		}
		row.Loop = s.Loop
		facets.Timers = s.Timers[:min(len(s.Timers), 20)]
		row.Facets = &facets
	}
}

func (s Snapshot) Apply(row *proto.Session) {
	s.ApplyPlan(row)
	s.ApplyTimers(row)
	if len(s.Artifacts) != 0 || s.Progress != nil || s.Turn != nil {
		var facets proto.SessionFacets
		if row.Facets != nil {
			facets = *row.Facets
		}
		if len(s.Artifacts) != 0 {
			kept := slices.DeleteFunc(slices.Clone(s.Artifacts), func(a proto.ArtifactFacet) bool { return a.Op == proto.ArtifactOpDeleted })
			facets.Artifacts = kept[:min(len(kept), 50)]
		}
		facets.Progress, facets.Turn = s.Progress, s.Turn
		row.Facets = &facets
	}
	if len(s.Background) != 0 || len(s.BackgroundEnded) != 0 {
		// Background agents are projected onto row.Subagents, not row.Background.
		var bg []proto.BackgroundTask
		for _, task := range s.Background {
			if task.Kind != proto.TaskKindAgent {
				bg = append(bg, task)
			}
		}
		row.Background = bg
		row.SetBackgroundEnded(s.BackgroundEnded)
	}
	if len(s.Subagents) != 0 {
		row.Subagents = mergeSubagents(row.Subagents, s.Subagents)
	}
}

// mergeSubagents keeps the file-backed details already on the row without resurrecting a finished
// subagent back to running from an unclosed transcript snapshot.
func mergeSubagents(existing, derived []proto.Subagent) []proto.Subagent {
	out := slices.Clone(existing)
	for _, agent := range derived {
		i := slices.IndexFunc(out, func(a proto.Subagent) bool { return a.ID == agent.ID })
		if i < 0 {
			out = append(out, agent)
			continue
		}
		if agent.Status == "" {
			continue
		}
		if !out[i].Running {
			if !agent.Running {
				out[i].Status = agent.Status
			}
			continue
		}
		if !agent.Running {
			if agent.UpdatedAt.IsZero() || out[i].UpdatedAt.IsZero() || !out[i].UpdatedAt.After(agent.UpdatedAt.Add(time.Second)) {
				out[i].Status, out[i].Running = agent.Status, false
			}
			continue
		}
		out[i].Status = agent.Status
	}
	return out
}

// ApplyContext attaches the already measured context separately from cumulative billing usage.
func ApplyContext(row *proto.Session) {
	var meter *proto.ContextMeter
	if row.Facets != nil {
		meter = row.Facets.Context
	}
	if row.Compaction == nil && (meter != nil || row.ContextTokens == 0 && row.ContextWindow == 0) {
		return
	}
	var facets proto.SessionFacets
	if row.Facets != nil {
		facets = *row.Facets
	}
	if meter == nil {
		meter = &proto.ContextMeter{Used: int64(row.ContextTokens), Window: int64(row.ContextWindow), Source: proto.ContextSourceReported}
		if breakdown := row.ContextBreakdown(); breakdown != nil && breakdown.AutoCompactThreshold != nil {
			meter.AutoCompactAt = int64(*breakdown.AutoCompactThreshold)
		}
	}
	if row.Compaction != nil {
		copy := *meter
		copy.Compacting = proto.Bool(row.Compaction.State == proto.CompactionRunning)
		meter = &copy
	}
	facets.Context, row.Facets = meter, &facets
}
