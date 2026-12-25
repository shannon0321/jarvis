// Package external drives threads in an app-server that Persona does not own.
package external

import (
	"context"
	"errors"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
)

type Caller interface {
	Call(ctx context.Context, method string, params, result any) error
}

type DeliveryErrors struct {
	Refuse    func(string, string, map[string]any) error
	Uncertain func(error) error
}

type Turns struct {
	wire     Caller
	delivery DeliveryErrors
}

func New(wire Caller, delivery DeliveryErrors) Turns {
	return Turns{wire: wire, delivery: delivery}
}

type settingsBusyError string

func (err settingsBusyError) Error() string { return string(err) }

const ErrSettingsBusy settingsBusyError = "the Codex turn is still running"

type Thread struct {
	ID, Turn, Status, Parent string
}

type Settings struct {
	Model, Effort string
	ClearEffort   bool
}

type TurnReceipt struct {
	StartAttempted, NativeRefusal bool
	TurnID                        string
	Settings                      Settings
}

type Skill struct {
	Name, Path string
}

type Input struct {
	Text   string
	Skills []Skill
	Images []string
}

func (in Input) items() []map[string]any {
	items := make([]map[string]any, 0, len(in.Skills)+len(in.Images)+1)
	for _, skill := range in.Skills {
		items = append(items, map[string]any{"type": "skill", "name": skill.Name, "path": skill.Path})
	}
	if in.Text != "" {
		items = append(items, map[string]any{"type": "text", "text": in.Text, "text_elements": []any{}})
	}
	for _, path := range in.Images {
		items = append(items, map[string]any{"type": "localImage", "path": path})
	}
	return items
}

// Send steers a known turn. Only a definitive no-active-turn response permits a
// new start. The settings picker runs only when a new turn can use its values.
func (t Turns) Send(ctx context.Context, thread Thread, input Input, explicit bool, activeTurn func(context.Context, string) string, settings func() (Settings, error)) (TurnReceipt, error) {
	items := input.items()
	if busyStatus(thread.Status) {
		if explicit {
			return TurnReceipt{}, ErrSettingsBusy
		}
		if thread.Turn == "" {
			thread.Turn = activeTurn(ctx, thread.ID)
		}
		if thread.Turn == "" {
			return TurnReceipt{}, t.delivery.Refuse("codex_busy", "这个轮次仍在运行，但尚未收到轮次标识：稍后再发", nil)
		}
		err := t.wire.Call(ctx, "turn/steer", map[string]any{"threadId": thread.ID, "input": items, "expectedTurnId": thread.Turn}, nil)
		if err == nil {
			return TurnReceipt{}, nil
		}
		if !appserver.NoActiveTurn(err) {
			return TurnReceipt{}, t.sendError(err)
		}
	}
	choice, err := settings()
	if err != nil {
		return TurnReceipt{}, t.delivery.Refuse("codex_refused", err.Error(), nil)
	}
	params := map[string]any{"threadId": thread.ID, "input": items}
	if choice.Model != "" {
		params["model"] = choice.Model
	}
	if choice.Effort != "" {
		params["effort"] = choice.Effort
	}
	var reply struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	receipt := TurnReceipt{StartAttempted: true, Settings: choice}
	if err := t.wire.Call(ctx, "turn/start", params, &reply); err != nil {
		var native *appserver.RPCError
		receipt.NativeRefusal = errors.As(err, &native)
		return receipt, t.sendError(err)
	}
	receipt.TurnID = reply.Turn.ID
	return receipt, nil
}

func (t Turns) sendError(err error) error {
	if conflict := t.delivery.WriterConflict(err); conflict != nil {
		return conflict
	}
	var native *appserver.RPCError
	if errors.As(err, &native) && (native.Code == -32601 || native.Code == -32602) {
		return t.delivery.Refuse("codex_refused", native.Error(), nil)
	}
	return t.delivery.Uncertain(err)
}

// WriterConflict reports a definite refusal from the app-server's writer lock.
func (d DeliveryErrors) WriterConflict(err error) error {
	var native *appserver.RPCError
	if !errors.As(err, &native) || native.Code != -32600 || !strings.Contains(strings.ToLower(native.Message), "already has an active writer") {
		return nil
	}
	return d.Refuse("codex_writer_busy", "这个 Codex 会话正由电脑上的另一个进程写入，这次没有发送：请在原 Codex 窗口或终端里继续；如果那边已退出，等它断开后刷新再试。",
		map[string]any{"detail": native.Error()})
}

func (t Turns) Interrupt(ctx context.Context, thread Thread, activeTurn func(context.Context, string) string) error {
	if thread.Turn == "" && thread.Parent == "" {
		thread.Turn = activeTurn(ctx, thread.ID)
	}
	if thread.Turn == "" || thread.Parent != "" {
		return t.delivery.Refuse("codex_read_only", "没有可停止的已观察轮次", nil)
	}
	return t.wire.Call(ctx, "turn/interrupt", map[string]any{"threadId": thread.ID, "turnId": thread.Turn}, nil)
}

// ReadActiveTurn finds a turn running before the observer joined the thread.
func (t Turns) ReadActiveTurn(ctx context.Context, thread string) string {
	var reply struct {
		Thread appserver.Thread `json:"thread"`
	}
	if t.wire.Call(ctx, "thread/read", map[string]any{"threadId": thread, "includeTurns": true}, &reply) != nil {
		return ""
	}
	turn := ""
	for _, observed := range reply.Thread.Turns {
		if observed.Status == "inProgress" {
			turn = observed.ID
		}
	}
	return turn
}

func (t Turns) Compact(ctx context.Context, thread Thread) error {
	busy := busyStatus(thread.Status)
	if !busy {
		var reply struct {
			Thread appserver.Thread `json:"thread"`
		}
		if err := t.wire.Call(ctx, "thread/read", map[string]any{"threadId": thread.ID, "includeTurns": false}, &reply); err != nil {
			return t.delivery.Refuse("codex_read_only", "没能读到会话在 app-server 上的状态，没有压缩："+err.Error(), nil)
		}
		busy = reply.Thread.Status.Type == "active"
	}
	if busy {
		return t.delivery.Refuse("codex_compact_busy", "Codex 正在运行这一轮，等它结束再压缩；这次什么都没发", nil)
	}
	err := t.wire.Call(ctx, "thread/compact/start", map[string]any{"threadId": thread.ID}, nil)
	var native *appserver.RPCError
	if errors.As(err, &native) {
		if native.Code == -32601 || native.Code == -32602 {
			return t.delivery.Refuse("codex_refused", native.Error(), nil)
		}
		return t.delivery.Uncertain(native)
	}
	if err != nil {
		return t.delivery.Uncertain(err)
	}
	return nil
}
