// Package sessiondigest formats the comparison key for session list publication.
package sessiondigest

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Key formats the fields that make a session list change. The previous key's length can seed the builder.
func Key(list []proto.Session, size int) string {
	var w keyWriter
	w.b.Grow(size)
	for i := range list {
		s := &list[i]
		w.str(s.SessionID, '|')
		w.str(s.Status, '|')
		w.str(s.Title, '|')
		w.str(s.PaneID, '|')
		w.str(s.SpaceName, '|')
		w.str(s.ParentSpaceID, '|')
		w.str(s.SlotName, '|')
		w.str(s.LastText, '|')
		w.int(s.UpdatedAt.Unix()/10, '|')
		w.quotes(s.Queued)
		w.b.WriteByte('|')
		w.str(s.Suggestion, '|')
		w.str(s.SpawnFrom, '\n')
		if s.AwaitingFirstMessage || s.TurnError != "" || s.TurnErrorKind != "" {
			fmt.Fprintf(&w.b, "turn:%t/%q/%q\n", s.AwaitingFirstMessage, s.TurnError, s.TurnErrorKind)
		}
		if s.TurnInterrupted {
			w.b.WriteString("turn_interrupted\n")
		}
		w.b.WriteString("hierarchy:")
		w.quote(s.ParentThreadID, '/')
		w.quote(s.ParentSessionID, '/')
		w.quote(s.ParentAgentID(), '/')
		w.quote(s.RootSessionID, '/')
		w.str(strconv.FormatBool(s.IsSubagent), '/')
		w.quote(s.RepoRoot, '/')
		w.quote(s.Worktree, '/')
		w.quote(s.Branch, '/')
		w.quote(s.SpaceID, '/')
		w.quote(s.SpaceKind, '\n')
		if h := s.Hierarchy; h != nil { // the node's of it: when it began, the parent a blocked runtime child asks for
			w.b.WriteString("lineage:")
			w.quote(h.AskingParentSessionID, '/')
			w.int(unixOf(&h.StartedAt), '\n')
		}
		if a := s.Aliases(); len(a) > 0 { // the ids its conversation went by, which the manager finds it by (agyaliases.go)
			w.b.WriteString("aliases:")
			w.quotes(a)
			w.b.WriteByte('\n')
		}
		if s.TitleSource != proto.TitleSourceUnknown || s.TitleManual || s.OutputTokens != 0 {
			w.b.WriteString("naming:")
			w.quote(s.TitleSource.String(), '/')
			w.str(strconv.FormatBool(s.TitleManual), '/')
			w.int(int64(s.OutputTokens), '\n')
		}
		writeContextBreakdownKey(&w, s.ContextBreakdown())
		if f := s.Facets; f != nil && (f.ContextTelemetry != nil || f.BackgroundTasks != nil || f.NativeContext != nil) {
			native := f.NativeContext // the Manager projects it (contextpolicy.Project)
			if native != nil {
				reading := *native
				reading.Sequence = 0 // the same reading taken again
				native = &reading
			}
			encoded, _ := json.Marshal(struct {
				Context *proto.ContextTelemetry
				Tasks   *proto.BackgroundTaskSnapshot
				Native  *proto.NativeObservation
			}{f.ContextTelemetry, f.BackgroundTasks, native})
			w.str(string(encoded), '\n')
		}
		if f := s.Facets; f != nil {
			w.quote(f.TurnPhase, '/')
			w.quote(f.TurnThinkingPreview, '\n')
			if f.InstructionFiles != nil { // nothing else may change with it
				w.b.WriteString("instructions:")
				w.quotes(f.InstructionFiles)
				w.b.WriteByte('\n')
			}
		}
		writeUltracodeKey(&w, s)
		if s.ServiceTier != "" || len(s.ServiceTiers) > 0 {
			fmt.Fprintf(&w.b, "speed:%q/%v\n", s.ServiceTier, s.ServiceTiers)
		}
		// A completed background scan can discover a fallback without a new transcript revision or status.
		if s.ModelFallback != nil || s.TurnErrorCode != "" {
			fmt.Fprintf(&w.b, "model-fallback:%+v/%q\n", s.ModelFallback, s.TurnErrorCode)
		}
		if s.ModelRestore != nil { // a restore asked (model_restore.go): no new revision says so
			fmt.Fprintf(&w.b, "model-restore:%+v\n", *s.ModelRestore)
		}
		if s.Activity != "" { // a new step shows at once, not with the next 10 s of updated_at
			w.b.WriteString("activity:")
			w.str(s.Activity, '/')
			w.int(unixOf(s.ActivityAt), '\n')
		}
		// Restored runtime metadata changes assistant classification without a new runtime event. An engine runtime's
		// session names the workspace it is in (runtimeworkspaces.go): a move to another is a change.
		if s.SourceKind == "runtime" {
			w.b.WriteString("runtime-state:")
			w.quote(s.Cwd, '/')
			w.quote(s.Launcher, '/')
			w.str(strconv.FormatBool(s.StartedByPersona), '/')
			w.quote(s.WorkspaceID, '\n')
		}
		// A new reason or link alone is a change.
		w.b.WriteString("attention:")
		w.quote(s.AttentionReason, '/')
		w.quote(s.FailureReason, '/')
		w.str(s.ExternalURL, '\n')
		// The pane's place in its tab, present or not: a swap or a closed shell pane changes only this (and 0 is not none).
		w.b.WriteString("pane:")
		w.str(s.SlotID, '/')
		w.int(int64(s.SlotIndex), '/')
		if s.PaneIndex != nil {
			w.int(int64(*s.PaneIndex), '\n')
		} else {
			w.str("none", '\n')
		}
		if c := s.Compaction; c != nil {
			w.b.WriteString("compaction:")
			w.str(c.State, '/')
			w.int(c.StartedAt.Unix(), '\n')
		}
		if s.ContextRestartRecommended {
			w.b.WriteString("context-restart\n")
		}
		// A Codex thread's effort, which may change on the computer without a turn (codex_effort.go).
		if len(s.Efforts) > 0 {
			fmt.Fprintf(&w.b, "effort:%s/%v\n", s.Effort, s.Efforts)
		}
		// The model, mode and effort the phone just switched show at once (#6334): such a change alone comes with no new
		// revision or status, and updated_at counts only in steps of 10 s.
		if s.Model != "" || s.PermissionMode != "" || s.Effort != "" {
			w.b.WriteString("modes:")
			w.quote(s.Model, '/')
			w.quote(s.PermissionMode, '/')
			w.quote(s.Effort, '\n')
		}
		if s.PendingEffort != nil {
			w.b.WriteString("pending-effort:")
			w.quote(*s.PendingEffort, '/')
			w.str(strconv.FormatBool(s.EffortChangeFailed), '\n')
		}
		if s.OffLauncher { // the scan of running claudes flips it with no turn of the agent (offlauncher.go)
			w.b.WriteString("off-launcher\n")
		}
		w.b.WriteString("source:")
		w.str(s.SourceKind, '/')
		w.str(s.SourceThreadID, '/')
		w.str(s.SourceInstanceID, '/')
		w.str(s.ReadOnlyReason, '/')
		w.caps(s.Capabilities)
		w.b.WriteByte('/')
		w.str(strconv.FormatBool(s.Attached), '/')
		w.str(s.CodexRoute, '/')
		w.str(s.CodexRouteNote, '\n')
		for _, t := range s.Background {
			w.str(t.ID, ',')
		}
		w.str(strconv.FormatBool(s.BackgroundWaiting), '\n')
		for _, t := range s.BackgroundEnded() {
			w.b.WriteString("ended:")
			w.str(t.ID, '/')
			w.str(t.Status, '/')
			w.int(unixOf(t.EndedAt), '\n')
		}
		// Workflow journals advance without changing the main transcript's rev, and so do its agents: each one's
		// latest tool call (its name, and its calls to tell one Read from the next) goes out as often as the
		// workflow cache reads them (workflowReadInterval). Tokens and the last text ride along. Each agent's id too:
		// a retried agent replaces its earlier attempt without changing any count (#2323).
		for _, run := range s.Workflows {
			w.b.WriteString("workflow:")
			w.str(run.TaskID, '/')
			w.str(run.Status, '/')
			w.quote(run.Phase, '/')
			w.int(int64(run.AgentsDone), '/')
			w.int(int64(run.AgentsStarted), '/')
			w.int(int64(run.AgentsRunning), '/')
			w.int(int64(run.AgentsFailed), '\n')
			for _, a := range run.Agents {
				w.str(a.ID, '/')
				if a.LatestTool != nil {
					w.b.WriteString(a.LatestTool.Name)
				}
				w.b.WriteByte('/')
				w.int(int64(a.Calls), ',')
			}
		}
		if loop := s.ToolLoop; loop != nil {
			w.b.WriteString("tool-loop:")
			w.quote(loop.Tool, '/')
			w.int(int64(loop.Count), '/')
			w.str(loop.Since.Format(time.RFC3339Nano), '\n')
		}
		if s.Loop != nil {
			w.b.WriteString("loop")
			w.tmp = strconv.AppendInt(w.tmp[:0], s.Loop.NextAt.Unix(), 10)
			w.b.Write(w.tmp)
		}
		if g := s.Goal; g != nil {
			w.b.WriteString("goal:")
			w.str(g.Status, '/')
			w.quote(g.Objective, '/')
			w.quote(g.Reason, '\n')
		}
		if p := s.Plan; p != nil { // a step done or started is pushed when it happens
			w.b.WriteString("plan:")
			w.int(int64(p.Done), '/')
			w.int(int64(p.Total), '/')
			w.quote(p.Current, '\n')
		}
		// A subagent's new call shows at once (its card says what it does now, #5602); the list goes out at most once a
		// second, with the poll. Its model and tokens ride along (#5030).
		for _, a := range s.Subagents {
			w.str(a.ID, ':')
			w.str(strconv.FormatBool(a.Running), ':')
			w.int(int64(a.Steps), ':')
			if a.LastTool != nil {
				w.str(a.LastTool.ID, ':')
			}
			w.int(a.UpdatedAt.Unix()/10, ',')
		}
		for _, p := range s.Ports {
			w.b.WriteString("port")
			w.int(int64(p.Port), '/')
			w.int(int64(p.PID), '/')
			w.str(p.Title, ',')
		}
	}
	return w.b.String()
}

// keyWriter writes the key's fields, each followed by its separator; tmp is the scratch numbers and quotes go
// through.
type keyWriter struct {
	b   strings.Builder
	tmp []byte
}

func (w *keyWriter) str(s string, sep byte) {
	w.b.WriteString(s)
	w.b.WriteByte(sep)
}

func (w *keyWriter) int(v int64, sep byte) {
	w.tmp = strconv.AppendInt(w.tmp[:0], v, 10)
	w.b.Write(w.tmp)
	w.b.WriteByte(sep)
}

// quote writes s as %q would.
func (w *keyWriter) quote(s string, sep byte) {
	w.tmp = strconv.AppendQuote(w.tmp[:0], s)
	w.b.Write(w.tmp)
	w.b.WriteByte(sep)
}

// caps writes a session's capabilities by value, as %v would print them with Modes dereferenced ("<nil>" when absent).
// Never through fmt: Modes is a pointer, and a fresh one each poll would print a new address and change the key every
// second.
func (w *keyWriter) caps(c *proto.SessionCapabilities) {
	if c == nil {
		w.b.WriteString("<nil>")
		return
	}
	w.b.WriteString("&{")
	for _, v := range [...]bool{c.Read, c.Send, c.Interrupt, c.Approve, c.Terminal, c.Attach} {
		w.str(strconv.FormatBool(v), ' ')
	}
	if c.Modes == nil {
		w.b.WriteString("<nil>")
	} else {
		w.b.WriteString(strconv.FormatBool(*c.Modes))
	}
	if c.Ultracode != nil {
		w.b.WriteString(" ultracode=" + strconv.FormatBool(*c.Ultracode))
	}
	if c.Model != nil {
		w.b.WriteString(" model=" + strconv.FormatBool(*c.Model))
	}
	if c.Close != nil {
		w.b.WriteString(" close=" + strconv.FormatBool(*c.Close))
	}
	if c.Rename != nil {
		w.b.WriteString(" rename=" + strconv.FormatBool(*c.Rename))
	}
	if c.Rewind != nil {
		w.b.WriteString(" rewind=" + strconv.FormatBool(*c.Rewind))
	}
	if c.RewindCode != nil {
		w.b.WriteString(" rewind_code=" + strconv.FormatBool(*c.RewindCode))
	}
	if c.PluginInput {
		w.b.WriteString(" plugin_input=true")
	}
	if c.QueueNextTurn {
		w.b.WriteString(" queue_next_turn=true")
	}
	if log := c.TurnReceipts; log != nil {
		w.b.WriteString(" turns=")
		w.int(log.Cursor, '/')
		w.int(log.Foreground, '/')
		w.int(int64(len(log.Pending)), ' ')
	}
	if c.StopCause != "" {
		w.b.WriteString(" stop_cause=")
		w.b.WriteString(string(c.StopCause))
	}
	w.b.WriteByte('}')
}

// quotes writes a list of strings as %q would ([] when empty, the rare others through fmt).
func (w *keyWriter) quotes(list []string) {
	if len(list) == 0 {
		w.b.WriteString("[]")
		return
	}
	fmt.Fprintf(&w.b, "%q", list)
}

func unixOf(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func writeContextBreakdownKey(w *keyWriter, bd *proto.ContextBreakdown) {
	if bd == nil {
		return
	}
	w.b.WriteString("ctxbd:")
	w.str(bd.Source, '/')
	for _, p := range [...]*int{bd.SystemAndRules, bd.ToolsAndMCP, bd.Conversation, bd.ToolOutputs, bd.Free, bd.AutoCompactThreshold} {
		if p == nil {
			w.b.WriteString("-/")
		} else {
			w.int(int64(*p), '/')
		}
	}
	w.b.WriteByte('\n')
}

func writeUltracodeKey(w *keyWriter, s *proto.Session) {
	if s.Ultracode == nil && s.UltracodeNote == "" && !s.UltracodePending && s.UltracodeLostAt == nil {
		return
	}
	w.b.WriteString("ultracode:")
	switch {
	case s.Ultracode == nil:
		w.str("unknown", '/')
	case *s.Ultracode:
		w.str("on", '/')
	default:
		w.str("off", '/')
	}
	w.quote(s.UltracodeNote, '/')
	if s.UltracodePending {
		w.b.WriteByte('p')
	}
	if s.UltracodeLostAt != nil {
		w.int(s.UltracodeLostAt.UnixNano(), '/')
	}
	w.b.WriteByte('\n')
}
