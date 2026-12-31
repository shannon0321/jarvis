package assistantrt

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesswire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CompanionModel is the model and automatic compaction selection carried on startup and input.
type CompanionModel struct {
	Model, Effort  string
	Main           bool
	MainWindow     int
	ReleaseMinutes int
}

func (m CompanionModel) apply(args map[string]any) {
	if m.Model != "" {
		args["model"] = m.Model
	}
	if m.Effort != "" {
		args["effort"] = m.Effort
	}
	if m.Main {
		args["is_main"] = true
		args["main_compact_window"] = m.MainWindow
		args["idle_compaction"] = assistantwire.IdleCompaction{ReleaseMinutes: m.ReleaseMinutes}
	}
}

type CompanionStart struct {
	Cwd, PermissionMode string
	Model               CompanionModel
}

func (s CompanionStart) Arguments() map[string]any {
	args := map[string]any{"assistant": true, "cwd": s.Cwd}
	if s.PermissionMode != "" {
		args["permission_mode"] = s.PermissionMode
	}
	s.Model.apply(args)
	return args
}

type CompanionInput struct {
	ID, Text, Context, MemoryDir, Mode, ClientMsgID string
	Images                                          []proto.Image
	Model                                           CompanionModel
	Priority, WaitForIdle                           bool
}

func (in CompanionInput) Arguments() map[string]any {
	args := map[string]any{"assistant": true, "session_id": in.ID, "text": in.Text, "images": in.Images, "memory_dir": in.MemoryDir}
	if in.Mode != "" {
		args["mode"] = in.Mode
	}
	if in.ClientMsgID != "" {
		args["client_msg_id"] = in.ClientMsgID
	}
	if in.Context != "" {
		args["context"] = in.Context
	}
	if in.Priority {
		args["interject_background"] = true
	}
	if in.WaitForIdle {
		args[assistantwire.WaitForIdleInput] = true
	}
	in.Model.apply(args)
	return args
}

// DeliverCompanion applies the priority-input deadline and separates native acceptance from queued delivery.
func DeliverCompanion(ctx context.Context, budget time.Duration, input CompanionInput, send func(context.Context, CompanionInput) (json.RawMessage, error)) (harnesswire.SendReceipt, error) {
	if input.Priority {
		budget = min(budget, 3*time.Second)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	response, err := send(ctx, input)
	if err != nil {
		return harnesswire.SendReceipt{}, err
	}
	return harnesswire.ReadSendReceipt(response), nil
}
