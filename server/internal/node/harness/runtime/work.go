package runtime

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	maxRuntimeSubagents  = 50
	maxRuntimeBackground = 50
	MaxTaskText          = 500
)

// projectWork keeps a row's subagents and background tasks to what the apps can use: subagents with a valid id, each
// addressable by the adapter, using "<session>@<id>" for older runtimes, background tasks with an id; text clipped, the
// lists bounded. Only built-in local runtimes carry output files on this machine; external and daemon runtimes do not.
func (p Profile) projectWork(s *proto.Session, detailedWork bool) {
	clip := func(t string) string {
		if r := []rune(t); len(r) > MaxTaskText {
			return string(r[:MaxTaskText]) + "…"
		}
		return t
	}
	subs := s.Subagents[:0:0]
	seen := map[string]bool{}
	for _, a := range s.Subagents {
		if len(subs) == maxRuntimeSubagents || !p.ValidID(a.ID) || seen[a.ID] {
			continue
		}
		seen[a.ID] = true
		if !p.Caps.ChildSessionRefs || !p.ValidID(a.SessionID) || a.SessionID == s.SessionID {
			a.SessionID = s.SessionID + p.SubagentSeparator + a.ID
		}
		a.Description, a.LastText, a.Type, a.Model = clip(a.Description), clip(a.LastText), clip(a.Type), clip(a.Model)
		subs = append(subs, a)
	}
	s.Subagents = subs
	if len(s.Subagents) == 0 {
		s.Subagents = nil
	}
	localOutput := p.Builtin && !p.Daemon
	tasks := func(source []proto.BackgroundTask, limit int) []proto.BackgroundTask {
		bg := source[:0:0]
		for _, t := range source {
			if len(bg) == limit || strings.TrimSpace(t.ID) == "" {
				continue
			}
			switch {
			case t.Kind == "agent":
			case detailedWork && (t.Kind == "monitor" || t.Kind == "workflow"):
			default:
				t.Kind = "shell"
			}
			outputFile := ""
			if localOutput {
				outputFile = strings.TrimSpace(t.OutputFile)
			}
			t.ID, t.Description, t.Command, t.OutputFile = clip(t.ID), clip(t.Description), clip(t.Command), outputFile
			bg = append(bg, t)
		}
		if len(bg) == 0 {
			return nil
		}
		return bg
	}
	s.Background = tasks(s.Background, maxRuntimeBackground)
	s.SetBackgroundEnded(tasks(s.BackgroundEnded(), 8))
}
