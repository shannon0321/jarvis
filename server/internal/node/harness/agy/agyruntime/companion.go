package agyruntime

import (
	"context"
	"io"
	"net"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CompanionDriver serves the local Antigravity runtime and exposes its live notices.
type CompanionDriver interface {
	Serve(context.Context, io.ReadWriteCloser) error
	OverlayNotices(string) []proto.Item
}

// CompanionHost supplies a driver and the host side of its runtime link.
type CompanionHost interface {
	OpenAgyDriver(context.Context, string) (CompanionDriver, func(), error)
	ConnectAgyDriver(context.Context, io.ReadWriteCloser)
}

// Companion supervises the in-process driver when a separate runner owns no Antigravity runtime.
type Companion struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	wake     chan struct{}
	instance string
	driver   CompanionDriver
}

func (c *Companion) Instance() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.instance
}

func (c *Companion) Notices(id string) []proto.Item {
	c.mu.Lock()
	driver := c.driver
	c.mu.Unlock()
	if driver == nil {
		return nil
	}
	return driver.OverlayNotices(id)
}

func (c *Companion) Wake() {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Companion) Start(parent context.Context, host CompanionHost, newInstance func() string, logf func(string, ...any)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	done, wake := make(chan struct{}), make(chan struct{}, 1)
	c.cancel, c.done, c.wake = cancel, done, wake
	go c.run(ctx, done, wake, host, newInstance, logf)
}

func (c *Companion) Stop() {
	c.mu.Lock()
	if c.cancel == nil {
		c.mu.Unlock()
		return
	}
	c.cancel()
	c.cancel = nil
	done := c.done
	c.mu.Unlock()
	<-done
}

func (c *Companion) run(ctx context.Context, done chan struct{}, wake <-chan struct{}, host CompanionHost, newInstance func() string, logf func(string, ...any)) {
	defer close(done)
	for ctx.Err() == nil {
		if err := c.serve(ctx, done, host, newInstance()); err != nil && ctx.Err() == nil {
			logf("agy: native runtime: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
	}
}

func (c *Companion) serve(ctx context.Context, done <-chan struct{}, host CompanionHost, instance string) error {
	driver, stop, err := host.OpenAgyDriver(ctx, instance)
	if err != nil {
		return err
	}
	defer stop()
	c.mu.Lock()
	if c.done != done {
		c.mu.Unlock()
		return ctx.Err()
	}
	c.instance, c.driver = instance, driver
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.done == done {
			c.driver = nil
		}
		c.mu.Unlock()
	}()
	local, controller := net.Pipe()
	go host.ConnectAgyDriver(ctx, local)
	return driver.Serve(ctx, controller)
}
