package eval

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

var watchedEvents = []hookwire.Event{hookwire.SessionStart, hookwire.PreCompact, hookwire.NodeUpgrade}

// An event that only watches returns at once: the host's rules have not answered, its rule's handler is stuck and then
// denies, and none of it reaches the caller. A rule without a mode is an observer there.
func TestAnEventThatOnlyWatchesHoldsNothing(t *testing.T) {
	t.Parallel()
	for _, event := range watchedEvents {
		t.Run(string(event), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			hooksFile(t, dir, `{"id":"stuck","event":"`+string(event)+`","handler":{"type":"command","command":["stuck"],"timeout_ms":60000}}`)
			answer, release := make(chan struct{}), make(chan struct{})
			ran := make(chan hookwire.Invocation, 1)
			runner := &commands{answer: func(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (CommandResult, error) {
				ran <- in
				<-release
				return CommandResult{ExitCode: 2}, nil // a deny, were it a gate
			}}
			e := New(Dependencies{ConfigDir: dir, Commands: runner,
				Rules: func(context.Context, hookwire.Invocation) []hookwire.RuleConfig { <-answer; return nil }})
			done := make(chan Result)
			go func() {
				got, err := e.Run(t.Context(), hookwire.Invocation{Event: event, Payload: json.RawMessage(`{"n":1}`)}, nil)
				if err != nil {
					t.Error(err)
				}
				done <- got
			}()
			select {
			case got := <-done:
				if got.Action != hookwire.Pass || got.RuleID != "" {
					t.Fatalf("%+v", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the call waited for the host's rules or a handler")
			}
			close(answer)
			select {
			case in := <-ran:
				if in.Event != event || string(in.Payload) != `{"n":1}` || in.SchemaVersion != hookwire.SchemaVersion {
					t.Fatalf("%+v", in)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the rule never heard of it")
			}
			close(release)
			e.watch.busy.Wait()
		})
	}
}

// The host's own gate still answers in line at SessionStart (compaction recovery), whatever the rules there say.
func TestABuiltInGateStillAnswersAtSessionStart(t *testing.T) {
	t.Parallel()
	recovery := []hookwire.Context{{Text: "where you were"}}
	e := New(Dependencies{Providers: []Provider{{ID: "recovery", Event: hookwire.SessionStart,
		Evaluate: func(context.Context, hookwire.Invocation) (hookwire.Decision, error) {
			return hookwire.Decision{Action: hookwire.InjectContext, InjectContext: recovery}, nil
		}}}})
	got := run(t, e, hookwire.Invocation{Event: hookwire.SessionStart})
	if got.Action != hookwire.InjectContext || !slices.Equal(got.InjectContext, recovery) {
		t.Fatalf("%+v", got)
	}
}

// A rule of an event that only watches may not say it decides or adds anything.
func TestARuleOfAWatchOnlyEventMayNotDecide(t *testing.T) {
	t.Parallel()
	command := `"handler":{"type":"command","command":["/bin/true"]}`
	for _, event := range watchedEvents {
		for _, rule := range []string{command, `"mode":"observe",` + command,
			`"handler":{"type":"declarative","action":"emit_messages","emit_messages":[{"channel":"log","kind":"note","summary":"seen"}]}`} {
			if _, err := CheckRule(json.RawMessage(`{"id":"a","event":"` + string(event) + `",` + rule + `}`)); err != nil {
				t.Errorf("%s %s: %v", event, rule, err)
			}
		}
		for _, rule := range []string{`"mode":"gate",` + command,
			`"handler":{"type":"declarative","action":"deny"}`,
			`"handler":{"type":"declarative","action":"ask_owner"}`,
			`"handler":{"type":"declarative","action":"pass","inject_context":[{"text":"x"}]}`,
			`"handler":{"type":"declarative","action":"inject_context","inject_context":[{"text":"x"}]}`,
		} {
			_, err := CheckRule(json.RawMessage(`{"id":"a","event":"` + string(event) + `",` + rule + `}`))
			if err == nil || !strings.Contains(err.Error(), "only watches") {
				t.Errorf("%s %s: %v", event, rule, err)
			}
		}
	}
}
