// Package waitreport tracks opted-in MCP wait reporters per live call ID and relays nested approval/answer wait states
// back to the originating computer.
package waitreport

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/mcpwait"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Notifier emits node-targeted events back to devices.
type Notifier interface {
	Notify(devicewire.NodeEvent)
}

// Dependencies configures a waitreport Domain.
type Dependencies struct {
	Notifier func() Notifier
}

// Domain owns live opted-in mcp.call wait reporters keyed by validated call ID.
type Domain struct {
	notifier func() Notifier

	mu    sync.Mutex
	waits map[string]*Reporter
}

// New constructs a waitreport Domain.
func New(deps Dependencies) *Domain {
	notifier := deps.Notifier
	if notifier == nil {
		notifier = func() Notifier { return nil }
	}
	return &Domain{notifier: notifier}
}

type waitEntry struct {
	id   uint64
	kind proto.MCPWaitKind
}

// Reporter belongs to one pending node request. Each open interaction has its own entry; resolving one removes that
// entry, and the newest remaining kind wins. With no interaction left, remote execution is the base state again.
type Reporter struct {
	machine string
	callID  string
	notify  func(devicewire.NodeEvent)

	mu    sync.Mutex
	next  uint64
	base  proto.MCPWaitKind
	stack []waitEntry
	done  bool
}

type contextKey struct{}

// Start opts in only a request that carries a valid UUID from a node whose hub advertised the feature. The manager
// records the origin itself: a later computer.elicit can only join this live call, never choose its machine. A
// duplicate live id or a devices implementation without Notify keeps the unknown fallback.
func (d *Domain) Start(ctx context.Context, machine, callID string, enabled bool) context.Context {
	notifier := d.notifier()
	if !enabled || !proto.ValidMCPWaitCallID(callID) || notifier == nil {
		return ctx
	}
	r := &Reporter{machine: machine, callID: callID, notify: notifier.Notify, base: proto.MCPWaitComputer}
	r.mu.Lock()
	d.mu.Lock()
	if d.waits[callID] != nil {
		d.mu.Unlock()
		r.mu.Unlock()
		return ctx
	}
	if d.waits == nil {
		d.waits = map[string]*Reporter{}
	}
	d.waits[callID] = r
	d.mu.Unlock()
	r.publishLocked(r.base)
	r.mu.Unlock()
	return withReporter(ctx, r)
}

// JoinElicit joins a nested elicitation to the reporter the manager issued for this call. It deliberately does not
// publish a new base state or register another call; the outer mcp.call owns the reporter's lifetime.
func (d *Domain) JoinElicit(ctx context.Context, callID string) context.Context {
	if !proto.ValidMCPWaitCallID(callID) {
		return ctx
	}
	d.mu.Lock()
	r := d.waits[callID]
	d.mu.Unlock()
	if r == nil {
		return ctx
	}
	return withReporter(ctx, r)
}

// End removes only the registration owned by this request. A duplicate id could not replace the live entry.
func (d *Domain) End(ctx context.Context) {
	r := From(ctx)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
	d.mu.Lock()
	if d.waits[r.callID] == r {
		delete(d.waits, r.callID)
	}
	d.mu.Unlock()
}

// Active reports whether callID currently has a live reporter registered.
func (d *Domain) Active(callID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.waits[callID] != nil
}

// From returns the active Reporter bound to ctx, if any.
func From(ctx context.Context) *Reporter {
	r, _ := ctx.Value(contextKey{}).(*Reporter)
	return r
}

// WithOrigin attaches an isolated reporter for unit tests exercising parameter correlation without a live notifier.
func WithOrigin(ctx context.Context, machine, callID string) context.Context {
	return withReporter(ctx, &Reporter{machine: machine, callID: callID, notify: func(devicewire.NodeEvent) {}})
}

func withReporter(ctx context.Context, r *Reporter) context.Context {
	ctx = mcpwait.WithPush(mcpwait.WithCall(ctx, r.callID), r.push)
	return context.WithValue(ctx, contextKey{}, r)
}

func (r *Reporter) publishLocked(kind proto.MCPWaitKind) {
	if r.done || r.notify == nil {
		return
	}
	params, err := json.Marshal(proto.MCPWaitEvent{CallID: r.callID, Kind: proto.NormalizeMCPWaitKind(kind)})
	if err != nil {
		return
	}
	r.notify(devicewire.NodeEvent{MachineID: r.machine, Event: proto.EventMCPWait, Params: params})
}

func (r *Reporter) push(kind proto.MCPWaitKind) func() {
	kind = proto.NormalizeMCPWaitKind(kind)
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return func() {}
	}
	r.next++
	entry := waitEntry{id: r.next, kind: kind}
	r.stack = append(r.stack, entry)
	r.publishLocked(kind)
	r.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.done {
				return
			}
			at := -1
			for i := range r.stack {
				if r.stack[i].id == entry.id {
					at = i
					break
				}
			}
			if at < 0 {
				return
			}
			r.stack = append(r.stack[:at], r.stack[at+1:]...)
			current := r.base
			if len(r.stack) > 0 {
				current = r.stack[len(r.stack)-1].kind
			}
			r.publishLocked(current)
		})
	}
}

// Push records kind on the context's active wait reporter and returns a one-time restoration callback.
func Push(ctx context.Context, kind proto.MCPWaitKind) func() {
	if r := From(ctx); r != nil {
		return r.push(kind)
	}
	return mcpwait.Push(ctx, kind)
}

// ApplyParams adds only the correlators the hub needs to relay an approval's wait kind back through the existing
// devices.notify channel. An existing machine_id belongs to the tool call and is never replaced; a mismatch with the
// reporter's origin disables wait updates for that call.
func ApplyParams(ctx context.Context, params map[string]any) {
	r := From(ctx)
	if r == nil {
		return
	}
	if value, present := params["machine_id"]; present {
		machine, ok := value.(string)
		if !ok || machine != r.machine {
			return
		}
	} else {
		params["machine_id"] = r.machine
	}
	params["call_id"] = r.callID
}

// PushInteraction translates an interaction into its wait kind and pushes it onto ctx's reporter.
func PushInteraction(ctx context.Context, ix proto.Interaction) func() {
	if kind, ok := mcpwait.InteractionKindFrom(ctx, ix.ID); ok {
		return Push(ctx, kind)
	}
	switch ix.Kind {
	case proto.IxPermission, proto.IxPlan:
		return Push(ctx, proto.MCPWaitApproval)
	case proto.IxQuestion, proto.IxElicitation:
		return Push(ctx, proto.MCPWaitAnswer)
	default:
		return func() {}
	}
}
