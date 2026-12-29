package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type controlRequest struct {
	Subtype  string          `json:"subtype"`
	ToolName string          `json:"tool_name"`
	ToolID   string          `json:"tool_use_id"`
	Input    json.RawMessage `json:"input"`
	// DecisionReason is why Claude Code asks instead of deciding by itself, in its words.
	DecisionReason string `json:"decision_reason"`
}

func (d *decoder) interact(child string, e envelope) {
	s := d.s
	req := e.Request
	id := s.row.SessionID + "-" + e.RequestID
	ix := proto.Interaction{ID: id, SessionID: s.row.SessionID, SessionTitle: s.row.Title, Cwd: s.row.Cwd, Agent: "claude",
		Kind: proto.IxPermission, ToolUseID: req.ToolID, ToolName: req.ToolName, ToolInput: req.Input, CreatedAt: d.cfg.Clock.Now()}
	if req.ToolName == "AskUserQuestion" {
		PopulateQuestion(req.Input, &ix)
	}
	if ix.Kind == proto.IxPermission {
		ix.AlwaysScope = proto.AlwaysNone // permissionAnswer grants this call only.
		ix.AgentPrompt, ix.Summary, ix.Reason = true, ToolSummary(req.ToolName, req.Input), strings.TrimSpace(req.DecisionReason)
	}
	d.mark(child, "control_request", req.Subtype)
	ctx, cancel := context.WithCancel(d.ctx)
	if d.w.cards == nil {
		d.w.cards = make(map[string]context.CancelFunc)
	}
	if d.w.cards[e.RequestID] != nil {
		cancel()
		return
	}
	d.w.cards[e.RequestID] = cancel
	s.row.Status = proto.StatusBlocked
	go func() {
		defer cancel()
		var answer proto.Resolution
		err := d.peer.Call(ctx, "interaction.create", map[string]any{"interaction": ix}, &answer)
		result := permissionAnswer(ix, answer)
		if ctx.Err() == nil {
			writeCtx, stop := context.WithTimeout(ctx, d.cfg.ControlTimeout)
			defer stop()
			err = d.w.write(writeCtx, map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": e.RequestID, "response": result,
			}})
		}
		if err != nil && ctx.Err() == nil {
			d.cfg.Logf("claude: permission response: %v", err)
		}
		s.mu.Lock()
		delete(d.w.cards, e.RequestID)
		if s.worker == d.w && s.turn != "" && len(d.w.cards) == 0 {
			s.row.Status = proto.StatusWorking
		}
		s.mu.Unlock()
		d.publish()
	}()
}

func (d *decoder) cancelCard(id string) {
	if cancel := d.w.cards[id]; cancel != nil {
		cancel()
	}
}

func (s *session) cancelCards(w *worker) {
	if w != nil {
		for _, cancel := range w.cards {
			cancel()
		}
	}
}

func permissionAnswer(ix proto.Interaction, answer proto.Resolution) map[string]any {
	if !answer.Dismiss && !answer.Cancel {
		if ix.Kind == proto.IxQuestion && len(answer.Answers) > 0 {
			return map[string]any{"behavior": "allow", "updatedInput": QuestionWithAnswers(ix.ToolInput, answer.Answers)}
		}
		if ix.Kind == proto.IxPermission && answer.Allow != nil && *answer.Allow {
			return map[string]any{"behavior": "allow", "updatedInput": ix.ToolInput}
		}
	}
	return map[string]any{"behavior": "deny", "message": cmp.Or(answer.Message, prompts.RenderQuestionCancelled())}
}

// HookPermission pairs the scope of a PermissionRequest with the exact key the Manager can revoke.
// Terminal hooks install their own whole-tool session rule instead.
func HookPermission(ix *proto.Interaction, assistant bool) {
	ix.Kind, ix.AgentPrompt, ix.Summary = proto.IxPermission, true, ToolSummary(ix.ToolName, ix.ToolInput)
	ix.AlwaysScope = proto.AlwaysTool
	if ix.ToolName == "Bash" {
		ix.AlwaysScope = proto.AlwaysCommands
	}
	if !assistant {
		return
	}
	tool := ix.ToolName
	if scope := fileRuleScope(tool, ix.ToolInput); scope != "" {
		// Claude matches all file writes under Edit, including Write and NotebookEdit.
		if tool != "Read" {
			tool = "Edit"
		}
		tool += "(" + scope + ")"
		ix.AlwaysScope = proto.AlwaysDirectory
	}
	ix.AlwaysKeys = []string{"tool:" + tool}
}

// fileRuleScope is the permission rule content for a file tool's call: its file's directory and below
// ("//abs/dir/**"), or "" for another tool or a path that is not absolute.
func fileRuleScope(name string, input json.RawMessage) string {
	switch name {
	case "Read", "Edit", "Write", "MultiEdit", "NotebookEdit":
	default:
		return ""
	}
	var a struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	}
	_ = json.Unmarshal(input, &a)
	p := a.FilePath
	if p == "" {
		p = a.NotebookPath
	}
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	dir := filepath.ToSlash(filepath.Dir(p))
	if !strings.HasPrefix(dir, "/") {
		dir = "/" + dir // a Windows drive path
	}
	return "/" + strings.TrimSuffix(dir, "/") + "/**"
}
