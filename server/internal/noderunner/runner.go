package noderunner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Env names the kinds that run in runners: a comma-separated list ("codex,claude"), or "all" for every kind that can
// (Externalized); "off" keeps every driver in the host. The resident service runs them all when it is unset
// (DefaultOn): it starts the runners, and its host and runners inherit its environment, so they all agree. A node
// with no service (`node --attach` or `--stdio` on its own) has nothing to start runners and keeps them in the host.
const Env = "PERSONA_NODE_RUNNERS"

// DefaultOn sets Env to "all" when it is not set: what the resident service runs with. "off" stays, the switch that
// keeps every driver in the host.
func DefaultOn() {
	if _, set := os.LookupEnv(Env); !set {
		_ = os.Setenv(Env, "all")
	}
}

// Enabled lists the kinds the environment puts in runners, of those that can run in one. None on Windows, where the
// service starts no runner (its supervisor starts each program anew instead of keeping detached ones).
func Enabled() []string {
	if runtime.GOOS == "windows" {
		return nil
	}
	var out []string
	if strings.TrimSpace(os.Getenv(Env)) == "all" {
		return slices.Clone(Externalized)
	}
	for _, k := range strings.Split(os.Getenv(Env), ",") {
		if k = strings.TrimSpace(k); Supports(k) && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// Runs reports whether kind runs in a runner here.
func Runs(kind string) bool { return slices.Contains(Enabled(), kind) }

// Rejoins reports whether a registered runner is expected at the next host.
// Kinds absent from the build reconnect to drain, even with no successor.
func Rejoins(kind string) bool { return !Supports(kind) || Runs(kind) }

// Gen is a build's generation as a registry name (proto.RunnerGen): its version, lower-cased, with anything else made
// a hyphen.
func Gen(version string) string { return proto.RunnerGen(version) }

// NewInstance is a fresh runner instance: the secret it proves itself with on runtime.sock.
func NewInstance() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Options is a runner: its record, the host's runtime socket, and its driver.
type Options struct {
	Dir, Socket string
	Record      Record
	// Serve serves one connection to the host until it ends; the driver and its turns outlive it.
	Serve func(context.Context, net.Conn) error
	// Idle: the driver runs no turn and holds no question. Held: the sessions it keeps, and whether the host told it
	// to drain (a newer generation is current). A draining runner that keeps no session and is idle steps aside: its
	// sessions moved to the current generation one by one at their turns' ends, and no turn is ever cut for it.
	Idle func() bool
	Held func() (sessions int, draining bool)
	// Stop, when set, ends the driver while the runner still holds its record: what it writes last is there before
	// another runner of its kind and generation can register and read it.
	Stop func()
	Logf func(string, ...any)
}

const (
	minWait        = 100 * time.Millisecond
	maxWait        = 2 * time.Second
	maxRefusalWait = time.Minute
	// asideAfter is how long a drained runner keeps nothing before it steps aside. It gives a session up before it has
	// stopped the session's server, for which it takes five seconds at most, and only then answers the host with the
	// session's record: ending in between lost it, and the next runner called the conversation's last turn cut off.
	asideAfter = 10 * time.Second
)

// Run registers the runner and serves the host on its runtime socket, dialing again whenever the host goes away (a
// reload, a crash), until ctx ends or the runner steps aside.
func Run(ctx context.Context, o Options) error {
	var d net.Dialer
	return run(ctx, o, d.DialContext)
}

func run(ctx context.Context, o Options, dial func(context.Context, string, string) (net.Conn, error)) error {
	lease, err := Register(o.Dir, o.Record)
	if err != nil {
		return err
	}
	defer lease.Close()
	if o.Stop != nil {
		defer o.Stop()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		var empty time.Time // since when it keeps nothing
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				if o.Held == nil || o.Idle == nil {
					continue
				}
				switch held, draining := o.Held(); {
				case !draining || held != 0 || !o.Idle():
					empty = time.Time{}
				case empty.IsZero():
					empty = now
				case now.Sub(empty) >= asideAfter:
					o.logf("runner %s %s: drained, stepping aside", o.Record.Kind, o.Record.Gen)
					cancel()
					return
				}
			}
		}
	}()
	var wait time.Duration
	for ctx.Err() == nil {
		host := Fingerprint(o.Socket)
		conn, err := dial(ctx, "unix", o.Socket)
		if err == nil {
			start := time.Now()
			err = o.Serve(ctx, conn)
			_ = conn.Close()
			if ctx.Err() != nil {
				break
			}
			// Drivers return an RPC error only for a refused runtime.hello
			// (including runtime_conflict). A successful dial proves no admission.
			var refusal *rpc.Error
			if errors.As(err, &refusal) {
				wait = min(max(wait*2, time.Second), maxRefusalWait)
				o.logf("runner %s %s: hello refused (%s), retry in %s or on host replacement", o.Record.Kind, o.Record.Gen, refusal.Code, wait)
				if waitForHost(ctx, o.Socket, host, wait) {
					wait = 0
				}
				continue
			}
			if err == nil || time.Since(start) >= maxWait {
				wait = 0
			}
			if err != nil {
				o.logf("runner %s %s: host connection ended: %v", o.Record.Kind, o.Record.Gen, err)
			}
		}
		wait = min(max(wait*2, minWait), maxWait)
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	return nil
}

// waitForHost keeps the runner's lease and turns while the rejecting host drains.
// Probe that host only after the backoff, but let a replacement in on the next tick.
func waitForHost(ctx context.Context, socket, host string, wait time.Duration) bool {
	until := time.Now().Add(wait)
	for remaining := wait; remaining > 0; remaining = time.Until(until) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(min(remaining, time.Second)):
			if Fingerprint(socket) != host {
				return true
			}
		}
	}
	return false
}

func (o Options) logf(f string, a ...any) {
	if o.Logf != nil {
		o.Logf(f, a...)
	}
}
