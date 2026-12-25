package usagewindows

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Clock supplies the current time to the sampler.
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// SamplerConfig wires an asynchronous bounded usage sampler for a local CLI source.
type SamplerConfig struct {
	Clock    Clock
	Timeout  time.Duration
	Sample   func(ctx context.Context, launcher string) (proto.UsageAccount, bool)
	OnSample func(proto.UsageAccount)
}

// Sampler serializes on-demand and event-driven quota reads with a cooldown and clean cancellation.
type Sampler struct {
	clock    Clock
	timeout  time.Duration
	sample   func(ctx context.Context, launcher string) (proto.UsageAccount, bool)
	onSample func(proto.UsageAccount)

	mu         sync.Mutex
	off        bool
	inFlight   bool
	generation uint64
	lastRun    time.Time
	cancel     context.CancelFunc
	done       chan struct{}
}

// NewSampler constructs a bounded asynchronous usage sampler.
func NewSampler(cfg SamplerConfig) *Sampler {
	clock := cfg.Clock
	if clock == nil {
		clock = realClock{}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 35 * time.Second
	}
	return &Sampler{
		clock:    clock,
		timeout:  timeout,
		sample:   cfg.Sample,
		onSample: cfg.OnSample,
	}
}

// SetEnabled enables or disables sampling. Disabling cancels any in-flight sample and discards its result.
func (s *Sampler) SetEnabled(on bool) {
	s.mu.Lock()
	s.off = !on
	var cancel context.CancelFunc
	if !on {
		s.generation++
		s.lastRun = time.Time{}
		cancel = s.cancel
		s.cancel = nil
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Stop cancels any in-flight sample without altering the enabled flag.
func (s *Sampler) Stop() {
	s.mu.Lock()
	s.generation++
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SeedLast records an already-cached sample timestamp so restarts honor the cooldown until it ages out.
func (s *Sampler) SeedLast(at time.Time) {
	if at.IsZero() {
		return
	}
	s.mu.Lock()
	if at.After(s.lastRun) {
		s.lastRun = at
	}
	s.mu.Unlock()
}

// Wait blocks until any currently running sample finishes delivering its callback.
func (s *Sampler) Wait() {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Trigger starts an asynchronous sample unless sampling is disabled, already running, or within minInterval.
func (s *Sampler) Trigger(ctx context.Context, launcher string, minInterval time.Duration) bool {
	if s.sample == nil {
		return false
	}
	now := s.clock.Now()
	s.mu.Lock()
	if s.off || s.inFlight || (!s.lastRun.IsZero() && now.Sub(s.lastRun) < minInterval) {
		s.mu.Unlock()
		return false
	}
	s.inFlight = true
	s.lastRun = now
	gen := s.generation
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout)
	s.cancel = cancel
	done := make(chan struct{})
	s.done = done
	s.mu.Unlock()

	go func() {
		defer close(done)
		defer cancel()
		account, ok := s.sample(runCtx, launcher)

		s.mu.Lock()
		s.inFlight = false
		s.cancel = nil
		accept := ok && !s.off && s.generation == gen && len(account.Windows) > 0
		s.mu.Unlock()

		if accept && s.onSample != nil {
			s.onSample(account)
		}
	}()
	return true
}
