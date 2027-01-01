package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// handshake is the request ID of the first thing a process is asked. Its answer is no part of the conversation.
const handshake = "persona-start"

// ready returns the session's process once its CLI has answered, starting the launcher when none runs. Every input waits
// for it: a launcher that refuses, or ends before it runs the CLI, has then been given nothing. The caller holds the
// session's operation lock.
func (c *connection) ready(ctx context.Context, s *session) (*worker, error) {
	s.mu.Lock()
	w := s.worker
	s.mu.Unlock()
	if w != nil && w.heard.Load() {
		if !w.gone() {
			return w, nil
		}
		c.ended(s, w, false)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	s.launching = cancel
	id, launcher := s.row.SessionID, cmp.Or(s.launch.Launcher, "claude")
	s.mu.Unlock()
	err := harness.Launch(ctx, c.cfg.Logf, "claude", id, launcher, func(ctx context.Context) error {
		return c.answered(ctx, s, launcher)
	})
	s.mu.Lock()
	s.launching, w = nil, s.worker
	s.mu.Unlock()
	if err != nil && w != nil {
		w.stop()
		<-w.done
	}
	if w != nil && w.gone() { // follow left it to this call
		c.ended(s, w, false)
		if err == nil {
			err = harness.LaunchFailed(launcher, w.ending(c.cfg.Clock.Now()))
		}
	}
	if err != nil {
		return nil, unsent(err)
	}
	return w, nil
}

// answered makes one launch, unless the launcher runs already, and waits for the CLI's answer.
func (c *connection) answered(ctx context.Context, s *session, launcher string) error {
	s.mu.Lock()
	w := s.worker
	s.mu.Unlock()
	if w == nil || w.gone() {
		if err := c.open(s); err != nil {
			return err
		}
		s.mu.Lock()
		w = s.worker
		s.mu.Unlock()
	}
	raw, err := w.ask(ctx, handshake, map[string]any{"subtype": "initialize"})
	if err == nil {
		// A session opened without input gets no system/init until its first turn.
		var init struct {
			CommandMenu
			Version string `json:"claude_code_version"`
		}
		_ = json.Unmarshal(raw, &init)
		s.mu.Lock()
		w.commands = init.CommandMenu.Rows()
		if init.Version != "" {
			s.overviewControl = HasContextUsage(init.Version)
		}
		c.askContext(s, w)
		s.mu.Unlock()
		return nil
	}
	var refusal *rpc.Error
	if errors.As(err, &refusal) {
		return nil
	}
	select {
	case <-w.done:
	case <-ctx.Done():
		if context.Cause(ctx) != harness.ErrOpenTimeout {
			w.stop()
			return ctx.Err()
		}
		if w.heard.Load() {
			return nil // it runs, and knows no handshake
		}
		w.stop()
		return harness.LaunchTimedOut(launcher)
	}
	now := c.cfg.Clock.Now()
	detail := w.ending(now)
	failed := harness.LaunchFailed(launcher, detail)
	if w.heard.Load() || now.Sub(w.born) >= harness.EarlyExitWindow {
		return failed
	}
	return &harness.FailedLaunch{Detail: detail, Err: failed}
}

// stopLaunch ends the launch an owner's Stop or Close found under way: its input is not sent.
func (s *session) stopLaunch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.launching != nil {
		s.launching()
	}
}

// gone reports that the process ended.
func (w *worker) gone() bool {
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

// unsent is a failure before Claude was given an input, saying so to a caller on the other side of a connection.
func unsent(err error) error {
	wire := rpc.Error{Message: err.Error()}
	if said := rpc.ErrorFrom(err); said != nil {
		wire = *said
	}
	if len(wire.Data) == 0 {
		wire.Data = json.RawMessage(`{"delivered":"none"}`)
	}
	return rpc.NotSent(&wire)
}
