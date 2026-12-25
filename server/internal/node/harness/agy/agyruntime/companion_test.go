package agyruntime

import (
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type companionFixture struct {
	connected chan string
	finished  chan struct{}
}

func (f companionFixture) OpenAgyDriver(_ context.Context, instance string) (CompanionDriver, func(), error) {
	return fixtureAgyDriver{f.connected, instance}, func() { close(f.finished) }, nil
}

func (f companionFixture) ConnectAgyDriver(_ context.Context, conn io.ReadWriteCloser) {
	_ = conn.Close()
}

type fixtureAgyDriver struct {
	connected chan<- string
	instance  string
}

func (d fixtureAgyDriver) Serve(ctx context.Context, conn io.ReadWriteCloser) error {
	defer conn.Close()
	d.connected <- d.instance
	<-ctx.Done()
	return ctx.Err()
}

func (d fixtureAgyDriver) OverlayNotices(id string) []proto.Item {
	return []proto.Item{{ID: id, Text: d.instance}}
}

func TestCompanionPublishesAndWithdrawsTheActiveDriver(t *testing.T) {
	t.Parallel()
	var companion Companion
	f := companionFixture{connected: make(chan string, 1), finished: make(chan struct{})}
	companion.Start(t.Context(), f, func() string { return "runtime-a" }, t.Logf)
	defer companion.Stop()
	if connected := <-f.connected; connected != "runtime-a" || companion.Instance() != connected {
		t.Fatalf("runtime instance = %q, serving %q", companion.Instance(), connected)
	}
	if got := companion.Notices("session"); len(got) != 1 || got[0].ID != "session" || got[0].Text != "runtime-a" {
		t.Fatalf("notices = %+v", got)
	}
	companion.Stop()
	select {
	case <-f.finished:
	default:
		t.Fatal("stop returned before the driver's cleanup")
	}
	if got := companion.Notices("session"); len(got) != 0 {
		t.Fatalf("notices from the stopped driver: %+v", got)
	}
}

type reconnectFixture struct {
	attempts chan string
}

func (f reconnectFixture) OpenAgyDriver(_ context.Context, instance string) (CompanionDriver, func(), error) {
	f.attempts <- instance
	return nil, nil, fmt.Errorf("fixture launch failure")
}

func (reconnectFixture) ConnectAgyDriver(context.Context, io.ReadWriteCloser) {}

func TestCompanionRetriesOnlyAfterWake(t *testing.T) {
	t.Parallel()
	var companion Companion
	f := reconnectFixture{attempts: make(chan string)}
	next := 0
	companion.Start(t.Context(), f, func() string { next++; return fmt.Sprintf("runtime-%d", next) }, t.Logf)
	defer companion.Stop()
	if first := <-f.attempts; first != "runtime-1" {
		t.Fatalf("first instance = %q", first)
	}
	select {
	case extra := <-f.attempts:
		t.Fatalf("unexpected retry %s", extra)
	default:
	}
	companion.Wake()
	if second := <-f.attempts; second != "runtime-2" {
		t.Fatalf("next instance = %q", second)
	}
}
