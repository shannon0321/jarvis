package inputdelivery

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// An owner response uses its own RPC and remains available while input is held.
func interactionTarget(p devicewire.NodeCall) (id string, message bool) {
	if TrustedHumanInput(p) || p.Caller == nil && (p.Ordered || p.Hold != nil) {
		return "", false
	}
	switch p.Method {
	case "session.send", assistantwire.DeviceSessionSendOnce, proto.MethodSessionSteer:
		message = true
	case assistantwire.DeviceAssistantSend:
		var target struct {
			Session string               `json:"session_id"`
			OnceID  string               `json:"once_id"`
			Source  *proto.MessageSource `json:"message_source"`
		}
		_ = json.Unmarshal(p.Params, &target)
		// Relayed assistant sends own durable queuing, coalescing, and native-question release
		// in assistant's relay book. Refuse with CodeInteractionPending rather than hiding them
		// inside held_operations with a queued receipt.
		return target.Session, target.OnceID == "" && (target.Source == nil || target.Source.Kind != proto.SourceSupervision)
	default:
		if !devicewire.IsSessionStart(p.Method) {
			return "", false
		}
		var start struct {
			Resume string `json:"resume_session_id"`
			Prompt string
		}
		_ = json.Unmarshal(p.Params, &start)
		return start.Resume, start.Prompt != ""
	}
	var target struct {
		Session string `json:"session_id"`
	}
	_ = json.Unmarshal(p.Params, &target)
	return target.Session, message
}

func pendingError(ctx context.Context) error {
	return &rpc.Error{Code: proto.CodeInteractionPending, Message: i18n.T(i18n.From(ctx), "devices-held.interaction_wait"),
		Data: json.RawMessage(`{"delivered":"none"}`)}
}

func PendingRefusal(err error) bool {
	return holdRefusal(err, screen.DialogOpen)
}

// A native interaction can hold either kind of input. Owner input also
// waits for a busy turn, while automation must respect an open dialog.
func holdRefusal(err error, additionalCode string) bool {
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != proto.CodeInteractionPending && re.Code != additionalCode {
		return false
	}
	var data struct {
		Delivered string
		Notice    bool
	}
	return json.Unmarshal(re.Data, &data) == nil && data.Delivered == "none" && (re.Code == proto.CodeInteractionPending || !data.Notice)
}

// BusyRefusal reports a refusal where the runtime was busy and wrote nothing.
func BusyRefusal(err error) bool {
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != assistantwire.CodeConversationBusy {
		return false
	}
	if len(re.Data) == 0 {
		return true
	}
	var data struct {
		Delivered string `json:"delivered"`
	}
	return json.Unmarshal(re.Data, &data) == nil && (data.Delivered == "" || data.Delivered == "none")
}

// Queue admits an already accepted message to the durable per-session outbox.
type Queue struct {
	Behind func(context.Context, devicewire.NodeCall, string, string) error
	Hold   func(context.Context, devicewire.NodeCall, string, string) error
}

// Gate serializes competing sends within a session. Answers and interrupts bypass the queue.
type Gate struct {
	mu    sync.Mutex
	tails map[[2]string]chan struct{}
}

type heldParams[T any] struct {
	RequestFields
	ClientMsgID T `json:"client_msg_id"`
}

func (g *Gate) Deliver(ctx context.Context, p devicewire.NodeCall, draining bool, pending func(string) bool, queue Queue,
	send func() (json.RawMessage, error)) (json.RawMessage, error) {
	if p.InteractionHold != nil && TrustedHumanInput(p) && p.Method == "session.send" && !draining {
		return g.direct(ctx, p, queue, send)
	}
	p.InteractionHold = nil
	session, message := interactionTarget(p)
	if session == "" {
		return send()
	}
	if draining || !message {
		if pending(session) {
			return nil, pendingError(ctx)
		}
		return send()
	}
	release, err := g.admit(ctx, [2]string{p.MachineID, session})
	if err != nil {
		return nil, rpc.NotSent(err)
	}
	defer release()
	blocked := pending(session)
	var in heldParams[json.RawMessage]
	if err := json.Unmarshal(p.Params, &in); err != nil {
		return nil, err
	}
	var id string
	if json.Unmarshal(in.ClientMsgID, &id) != nil || id == "" {
		id = "held-input-" + rand.Text()
		p.Params, err = json.Marshal(heldParams[string]{in.RequestFields, id})
		if err != nil {
			return nil, err
		}
	}
	p.Hold, p.Ordered, p.TimeoutMS, p.Request = nil, false, 0, ""
	// The original turn may finish while the owner answers. The deferred input
	// can then open a new turn through the ordinary native send.
	if p.Method == proto.MethodSessionSteer {
		p.Method = "session.send"
	}
	if !blocked {
		if err := queue.Behind(ctx, p, session, id); err != nil {
			return nil, err
		}
		out, err := send()
		if !PendingRefusal(err) {
			return out, err
		}
	}
	if err := queue.Hold(ctx, p, session, id); err != nil {
		return nil, err
	}
	return nil, pendingError(ctx)
}

// Direct input gets its native attempt even if a card is visible. Only an
// explicit no-delivery reply can start an owner queue. A missing store receipt
// leaves the original refusal intact.
func (g *Gate) direct(ctx context.Context, p devicewire.NodeCall, queue Queue,
	send func() (json.RawMessage, error)) (json.RawMessage, error) {
	var target proto.SessionEchoParams
	if json.Unmarshal(p.Params, &target) != nil || target.SessionID == "" || target.ClientMsgID == "" {
		return send()
	}
	release, err := g.admit(ctx, [2]string{p.MachineID, target.SessionID})
	if err != nil {
		return nil, rpc.NotSent(err)
	}
	defer release()
	p.TimeoutMS, p.Request = 0, ""
	if err := queue.Behind(ctx, p, target.SessionID, target.ClientMsgID); err != nil {
		return nil, err
	}
	out, err := send()
	if holdRefusal(err, assistantwire.CodeConversationBusy) {
		if held := queue.Hold(ctx, p, target.SessionID, target.ClientMsgID); held != nil {
			return nil, held
		}
	}
	return out, err
}

// admit orders overlapping sends without holding the mutex during transport or storage.
func (g *Gate) admit(ctx context.Context, target [2]string) (func(), error) {
	next := make(chan struct{})
	g.mu.Lock()
	if g.tails == nil {
		g.tails = make(map[[2]string]chan struct{})
	}
	prior := g.tails[target]
	g.tails[target] = next
	g.mu.Unlock()
	release := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.tails[target] == next {
			delete(g.tails, target)
		}
		close(next)
	}
	if prior != nil {
		select {
		case <-prior:
		case <-ctx.Done():
			go func() { <-prior; release() }()
			return nil, ctx.Err()
		}
	}
	return release, nil
}
