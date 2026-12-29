package assistantrt

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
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

type CompanionReceipt struct {
	Accepted, Queued bool
}

// DeliverCompanion applies the priority-input deadline and separates native acceptance from queued delivery.
func DeliverCompanion(ctx context.Context, budget time.Duration, input CompanionInput, send func(context.Context, CompanionInput) (json.RawMessage, error)) (CompanionReceipt, error) {
	if input.Priority {
		budget = min(budget, 3*time.Second)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	response, err := send(ctx, input)
	if err != nil {
		return CompanionReceipt{}, err
	}
	var fields map[string]json.RawMessage
	if len(response) == 0 || json.Unmarshal(response, &fields) != nil {
		return CompanionReceipt{}, nil
	}
	return CompanionReceipt{
		Accepted: string(fields["accepted"]) == "true",
		Queued:   string(fields["queued"]) == "true",
	}, nil
}

// CommandOnly: text is one line that is a slash command, with or without arguments ("/compact", "/model opus"),
// and no picture goes with it. A path ("/data/logs") or a message of several lines is not.
func CommandOnly(text string, images int) bool {
	return images == 0 && !strings.ContainsAny(strings.TrimSpace(text), "\r\n") && CommandWord(text) != ""
}

// CommandWord is the lower-cased command at the start of text ("/compact"), "" when text does not start with one.
func CommandWord(text string) string {
	word, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	if len(word) < 2 || word[0] != '/' || !isASCIILetter(rune(word[1])) {
		return ""
	}
	for _, r := range word[2:] {
		if !isASCIILetter(r) && (r < '0' || r > '9') && r != '_' && r != '-' && r != ':' {
			return ""
		}
	}
	return strings.ToLower(word)
}

func isASCIILetter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }
