package assistant

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const mainExecutionKey = "assistant.main_execution"

type mainExecutionView = rollover.MainExecSnapshot

type mainExecutionBook struct {
	mu     sync.Mutex
	last   mainExecutionView
	loaded bool
}

// mainRouteMachine is also used by old integrations when no confirmed binding
// exists yet. The execution summary never uses this default as evidence.
func (v Settings) mainRouteMachine() string {
	if v.MainMachineID != "" {
		return v.MainMachineID
	}
	return v.MachineID
}

// mainNow is conversation id, or the main conversation when id is one it replaced ("" while the owner's next message has
// yet to start it).
func (v Settings) mainNow(id string) string {
	if slices.ContainsFunc(v.Former, func(f FormerMain) bool { return f.SessionID == id }) {
		return v.Main
	}
	return id
}

// confirmedMainMachine upgrades an old binding using an exact assistant row.
// Never take the newly selected default device as proof that it owns Main.
func (s *Service) confirmedMainMachine(ctx context.Context, v Settings) string {
	if v.Main == "" {
		return ""
	}
	if v.MainMachineID != "" {
		if s.fleetOn() {
			if m, ok := s.fleetMachine(v.MainMachineID); ok {
				return m.ID
			}
		}
		return v.MainMachineID
	}
	if c, ok := s.session(ctx, v.MachineID, v.Main); ok && c.Assistant && spaceOf(c) == "" {
		return v.MachineID
	}
	var found string
	for _, d := range s.devices(ctx) {
		if d.ID == v.MachineID {
			continue
		}
		if c, ok := s.session(ctx, d.ID, v.Main); ok && c.Assistant && spaceOf(c) == "" {
			if found != "" {
				return "" // multiple legacy copies; neither is a confirmed binding
			}
			found = d.ID
		}
	}
	return found
}

func (s *Service) mainExecution(ctx context.Context) mainExecutionView {
	v := s.settings(ctx)
	out := mainExecutionView{SessionID: v.Main, AssistantExecution: proto.AssistantExecution{State: proto.ExecutionUnknown}}
	out.MachineID = s.confirmedMainMachine(ctx, v)
	if out.MachineID == "" {
		return out
	}
	if v.MainMachineID == "" {
		// Remember a legacy main that was confirmed while its row was still available.
		_, _ = s.updateSettings(ctx, func(current *Settings) error {
			if current.Main == v.Main && current.MainMachineID == "" {
				current.MainMachineID = out.MachineID
			}
			return nil
		})
	}
	d, exists := s.device(ctx, out.MachineID)
	if !exists {
		out.MachineID = "" // the manager may no longer own this device
		return out
	}
	if !d.Online && !d.Reachable {
		out.State = proto.ExecutionOffline
	} else {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := s.call(cctx, out.MachineID, assistantwire.DeviceAssistantExecution, map[string]string{"session_id": v.Main}, &out.AssistantExecution)
		cancel()
		if err != nil || out.State == "" {
			out.AssistantExecution = proto.AssistantExecution{State: proto.ExecutionUnknown}
		}
	}
	if out.Source == "runtime" {
		out.Proxy = d.Name
	}
	return s.withLastMainExecution(ctx, out)
}

// Keep one confirmed observation per manager across link and manager restarts.
// A newer observation of a runtime without a location replaces any old one.
func (s *Service) withLastMainExecution(ctx context.Context, out mainExecutionView) mainExecutionView {
	b := &s.main.execution
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.settings(ctx).Main != out.SessionID {
		return out
	}
	st := s.store()
	if !b.loaded {
		if st == nil {
			b.loaded = true
		} else if _, err := st.Setting(ctx, mainExecutionKey, &b.last); err == nil {
			b.loaded = true
		}
	}
	merged, save := rollover.MergeMainExecution(b.last, out)
	if save && (st == nil || st.PutSetting(ctx, mainExecutionKey, merged) == nil) {
		b.last = merged
	}
	return merged
}
