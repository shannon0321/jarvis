package history

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type roomDeliveryKey struct{}

// ForRoomDelivery scopes a private receipt read to the room conversation.
// The input that owns the receipt may be on an earlier page or segment.
func ForRoomDelivery(ctx context.Context, session string) context.Context {
	return context.WithValue(ctx, roomDeliveryKey{}, session)
}

func isRoomDelivery(ctx context.Context) bool {
	session, _ := ctx.Value(roomDeliveryKey{}).(string)
	return session != ""
}

// PhysicalRead addresses a native session. A logical segment uses the configured
// devices even for a missing node, since its owning manager is already known.
type PhysicalRead struct {
	Machine, Method      string
	Params               json.RawMessage
	UseConfiguredDevices bool
}

// PhysicalSourceReader reads native history without using a logical conversation
// or durable page as its source.
type PhysicalSourceReader interface {
	ReadPhysical(context.Context, PhysicalRead) (json.RawMessage, error)
}

type Dependencies struct {
	Source    PhysicalSourceReader
	Available func(context.Context, string, string) error
	After     func(time.Duration) <-chan time.Time
}

type Domain struct {
	source     PhysicalSourceReader
	available  func(context.Context, string, string) error
	rememberMu sync.Mutex
	writes     map[[2]string][]rememberWork
	after      func(time.Duration) <-chan time.Time
}

func New(deps Dependencies) *Domain {
	if deps.After == nil {
		deps.After = time.After
	}
	return &Domain{source: deps.Source, available: deps.Available, writes: make(map[[2]string][]rememberWork), after: deps.After}
}

func IsReadMethod(method string) bool {
	switch method {
	case assistantwire.DeviceSessionItems, assistantwire.DeviceAssistantHandoff, "session.item", "session.image":
		return true
	default:
		return false
	}
}

func (d *Domain) Read(ctx context.Context, machine, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return d.read(ctx, PhysicalRead{Machine: machine, Method: method, Params: raw}, out)
}

func (d *Domain) ReadLogicalSegment(ctx context.Context, machine, method string, params json.RawMessage, out any) error {
	return d.read(ctx, PhysicalRead{Machine: machine, Method: method, Params: params, UseConfiguredDevices: true}, out)
}

func (d *Domain) read(ctx context.Context, req PhysicalRead, out any) error {
	raw, err := d.source.ReadPhysical(ctx, req)
	if err != nil || out == nil || len(raw) == 0 && !req.UseConfiguredDevices {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return err
	}
	switch v := out.(type) {
	case *Page:
		room := isRoomDelivery(ctx)
		for i := range v.Items {
			it := &v.Items[i]
			projectText(it.Role, it.Kind, &it.Text, room)
		}
	case *proto.Item:
		*v = ProjectReply(*v)
	}
	return nil
}

// Deliver passes typed source records directly to segment readers. The bus
// needs wire bytes and other callers may request a subset of the fields.
func Deliver(value, out any) error {
	if out == nil {
		return nil
	}
	switch v := value.(type) {
	case Page:
		if dst, ok := out.(*Page); ok {
			*dst = v
			return nil
		}
	case proto.Item:
		if dst, ok := out.(*proto.Item); ok {
			*dst = v
			return nil
		}
	case proto.Image:
		if dst, ok := out.(*proto.Image); ok {
			*dst = v
			return nil
		}
	}
	raw, ok := value.(json.RawMessage)
	if !ok {
		var err error
		raw, err = json.Marshal(value)
		if err != nil {
			return err
		}
	}
	if dst, ok := out.(*json.RawMessage); ok {
		*dst = raw
		return nil
	}
	return json.Unmarshal(raw, out)
}
