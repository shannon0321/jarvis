package modelcatalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Batch belongs to one caller's read phase. The dispatch context never
// inherits it. Only successful, non-refresh catalog reads are reusable.
type Batch struct {
	mu    sync.Mutex
	reads map[probeKey]*probe
}
type probeKey struct {
	device, method string
	scope          Scope
	params         [32]byte
}
type Scope struct {
	Launcher, Model, Tier, Permission, Directory, Role string
	Readonly                                           bool
}
type probe struct {
	done chan struct{}
	raw  json.RawMessage
	err  error
}
type batchKey struct{}
type request struct {
	batch *Batch
	scope Scope
}

func (b *Batch) Context(ctx context.Context, scope Scope) context.Context {
	return context.WithValue(ctx, batchKey{}, request{b, scope})
}

func Probe(ctx context.Context, call assistantwire.DeviceCall, read func() (json.RawMessage, error)) (json.RawMessage, error) {
	req, ok := ctx.Value(batchKey{}).(request)
	if !ok {
		return read()
	}
	switch call.Method {
	case assistantwire.DeviceDevicesList, assistantwire.DeviceLaunchersList, assistantwire.DeviceLaunchersModels:
	default:
		return read()
	}
	var options struct{ Refresh bool }
	if json.Unmarshal(call.Params, &options) != nil || options.Refresh {
		return read()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := probeKey{call.Device, call.Method, req.scope, sha256.Sum256(call.Params)}
	b := req.batch
	b.mu.Lock()
	if p := b.reads[key]; p != nil {
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.done:
			return p.raw, p.err
		}
	}
	if b.reads == nil {
		b.reads = make(map[probeKey]*probe)
	}
	p := &probe{done: make(chan struct{})}
	b.reads[key] = p
	b.mu.Unlock()
	p.raw, p.err = read()
	if p.err != nil {
		b.mu.Lock()
		delete(b.reads, key)
		b.mu.Unlock()
	}
	close(p.done)
	return p.raw, p.err
}

func Names(ctx context.Context, devices []assistantwire.Device, read func(context.Context, string) ([]proto.Launcher, bool), names func(assistantwire.Device, []proto.Launcher) []string) map[string][]string {
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := map[string][]string{}
	for _, d := range devices {
		if !d.Reachable {
			continue
		}
		wg.Go(func() {
			list, ok := read(ctx, d.ID)
			if !ok {
				return
			}
			values := names(d, list)
			mu.Lock()
			out[d.ID] = values
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}
