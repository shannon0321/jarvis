package assistant

import (
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/tooluse"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Tool calls are counted (assistant/tooluse): how often each tool is called on each runtime, how often it refuses and why.
// mcpCall records every call, the assistant's conversations' and the Agents', the same way.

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

// toolUseLoop loads the record, stores what it gains every toolUseFlushEvery, and once more when the manager stops.
func (s *Service) toolUseLoop(ctx context.Context) {
	s.toolUse.Load(ctx)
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
		}
	}
}

// recordToolCall records call and how it went, under the assistant's runtime when a conversation of its made it. Only a
// refusal of Persona's own tools goes along: what an extension or an MCP source answers can be anything.
func (s *Service) recordToolCall(ctx context.Context, call tooluse.Call, res proto.ToolResult, assistant bool) {
	if s.toolUse == nil {
		return
	}
	if assistant {
		call.Runtime = s.callerRuntime(ctx)
	}
	call.OK = !res.IsError
	if res.IsError && len(res.Content) > 0 && toolreg.Builtin(call.Tool) {
		call.Refusal = res.Content[0].Text
	}
	s.toolUse.Record(call)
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
