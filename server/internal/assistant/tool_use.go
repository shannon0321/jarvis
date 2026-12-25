package assistant

import (
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tooluse"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The assistant's conversations' tool calls are counted (assistant/tooluse): how often each tool is called on each
// runtime, with no argument value kept. mcpCall counts every call of an assistant conversation.

// newToolUse makes the record, on the assistant's store.
func (s *Service) newToolUse() *tooluse.Book {
	return tooluse.New(tooluse.Host{
		Load: func(ctx context.Context, key string, out any) (bool, error) {
			st := s.store()
			if st == nil {
				return false, nil
			}
			return st.Setting(ctx, key, out)
		},
		Save: func(ctx context.Context, key string, v any) error {
			st := s.store()
			if st == nil {
				return nil
			}
			return st.PutSetting(ctx, key, v)
		},
		Now:  time.Now,
		Logf: s.logf,
	})
}

// toolUseFlushEvery is how often what the record gained is stored.
const toolUseFlushEvery = 5 * time.Minute

// toolUseLoop loads the record, stores what it gains every toolUseFlushEvery, and once more when the manager stops;
// after loading and at every tick it runs adaptToolUse (tool_use_adapt.go).
func (s *Service) toolUseLoop(ctx context.Context) {
	s.toolUse.Load(ctx)
	s.adaptToolUse(ctx, true)
	ticker := time.NewTicker(toolUseFlushEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if err := s.toolUse.Flush(last); err != nil {
				s.logf("tool use: save: %v", err)
			}
			cancel()
			return
		case <-ticker.C:
			if err := s.toolUse.Flush(ctx); err != nil {
				s.logf("tool use: save: %v", err)
			}
			s.adaptToolUse(ctx, false)
		}
	}
}

// recordToolCall counts one call of an assistant conversation.
func (s *Service) recordToolCall(ctx context.Context, name string, res proto.ToolResult) {
	if s.toolUse == nil {
		return
	}
	s.toolUse.Record(tooluse.Call{Tool: name, Runtime: s.callerRuntime(ctx), OK: !res.IsError})
}

// runtimeCache holds callerRuntime's answer for a minute: it is asked on every call.
type runtimeCache struct {
	mu      sync.Mutex
	runtime string
	at      time.Time
}

// callerRuntime is the runtime the assistant's conversations run on, for the tool record: the main chat's launcher's
// kind (claude, codex, agy…), as AGENTS.md is worded for it (agentsRuntime). A side conversation on another launcher
// counts as the main chat's; the node does not say which runtime calls.
func (s *Service) callerRuntime(ctx context.Context) string {
	s.runtimeOfCalls.mu.Lock()
	defer s.runtimeOfCalls.mu.Unlock()
	if !s.runtimeOfCalls.at.IsZero() && time.Since(s.runtimeOfCalls.at) < time.Minute {
		return s.runtimeOfCalls.runtime
	}
	settings := s.settings(ctx)
	launcher := cmp.Or(s.mainLauncherNow(ctx), settings.Launcher)
	kind := ""
	if launcher != "" {
		kind = cmp.Or(s.launcherCLISeen(ctx, settings.MachineID, launcher), harnesspolicy.NamedCLI(launcher))
	}
	s.runtimeOfCalls.runtime, s.runtimeOfCalls.at = kind, time.Now()
	return kind
}
