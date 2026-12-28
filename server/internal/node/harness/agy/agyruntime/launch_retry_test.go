package agyruntime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// failingLauncher ends each server it starts before the CLI's first frame, until ends of them did. It keeps what those
// were given.
type failingLauncher struct {
	mu       sync.Mutex
	ends     int
	launches int
	given    []string
}

func (l *failingLauncher) keep(t *testing.T) func(*RuntimeConfig) {
	return func(cfg *RuntimeConfig) {
		start := cfg.Start
		cfg.Start = func(ctx context.Context, id, cwd, launcher, ticket string, profile ServerProfile) (Server, error) {
			l.mu.Lock()
			l.launches++
			fails := l.launches <= l.ends
			l.mu.Unlock()
			if !fails {
				return start(ctx, id, cwd, launcher, ticket, profile)
			}
			agent := newFakeAgent(profile)
			go func() {
				for frame := range agent.frames {
					l.mu.Lock()
					l.given = append(l.given, frame.Method+" "+string(frame.Params))
					l.mu.Unlock()
					_ = agent.Stop()
				}
			}()
			return agent, nil
		}
	}
}

// failing makes the next n launches fail, and says how many there were before.
func (l *failingLauncher) failing(n int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ends = l.launches + n
	return l.launches
}

// told is how many of the frames given to the servers that failed hold text, and how many servers there were.
func (l *failingLauncher) told(text string) (frames, launches int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, frame := range l.given {
		if strings.Contains(frame, text) {
			frames++
		}
	}
	return frames, l.launches
}

const agyLaunchPrompt = "Check the example build"

// The CLI opens the conversation before it is given a message, so a launcher that ended first has taken none. The launch
// is made again, and the message goes to the one server that came up.
func TestAFailedAgyLaunchIsMadeAgainAndTheMessageGoesInOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		launcher := &failingLauncher{ends: 2}
		f := newFixture(t, launcher.keep(t))
		defer f.close()
		start := f.call(t, "session.start", "agy-"+fixtureCascade, map[string]any{"cwd": f.cwd, "prompt": agyLaunchPrompt})
		var agent *fakeAgent
		select {
		case agent = <-f.agents:
		case err := <-start.done:
			_, launches := launcher.told("")
			t.Fatalf("the start ended after %d launches: %v", launches, err)
		}
		agent.open(t, acp.MethodSessionNew)
		if prompt := agent.expect(t, acp.MethodSessionPrompt); !strings.Contains(string(prompt.Params), agyLaunchPrompt) {
			t.Fatalf("prompt = %s", prompt.Params)
		}
		f.writeStep(t, 0, "USER_INPUT")
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		frames, launches := launcher.told(agyLaunchPrompt)
		if frames != 0 || launches != 3 || len(agent.frames) != 0 {
			t.Fatalf("%d failed launches took the message, %d launches in all, %d more frames to the last", frames, launches, len(agent.frames))
		}
	})
}

// A launcher that never comes up fails the start, and the message of a send that wakes a session, as not delivered.
func TestAnAgyLauncherThatNeverComesUpDeliversNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		launcher := &failingLauncher{}
		f := newFixture(t, launcher.keep(t))
		defer f.close()
		id, agent := f.started(t, nil)
		f.stored(t)
		_ = agent.Stop()
		synctest.Wait()
		for _, call := range []struct {
			method, id string
			fields     map[string]any
		}{
			{"session.send", id, map[string]any{"text": agyLaunchPrompt}},
			{"session.start", "agy-" + fixtureChild, map[string]any{"cwd": f.cwd, "prompt": agyLaunchPrompt}},
		} {
			before, begun := launcher.failing(100), time.Now()
			err := f.call(t, call.method, call.id, call.fields).wait(t)
			frames, launches := launcher.told(agyLaunchPrompt)
			t.Logf("%s: %v; %d launches in %s, message written %d times", call.method, err, launches-before, time.Since(begun), frames)
			var refused *rpc.Error
			var data struct{ Delivered string }
			if !errors.As(err, &refused) || refused.Code != "unavailable" || json.Unmarshal(refused.Data, &data) != nil || data.Delivered != "none" {
				t.Fatalf("%s ended with %#v, want unavailable with nothing delivered", call.method, err)
			}
			if frames != 0 || launches-before != 4 || time.Since(begun) > 10*time.Second {
				t.Fatalf("%s: the message went in %d times over %d launches in %s", call.method, frames, launches-before, time.Since(begun))
			}
		}
	})
}
