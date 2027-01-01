package rpc

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func TestReadAheadKeepsRequestsBehindEventsAndDrainsAtEOF(t *testing.T) {
	for _, retire := range []bool{false, true} {
		name := "drain"
		if retire {
			name = "retire"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				p := New("client", io.Discard)
				p.IndependentReplies = map[string]bool{"read": true}
				release := make(chan struct{})
				var observed []string
				p.OnEvent = func(event string, _ json.RawMessage) {
					if event == "first" {
						<-release
					}
					observed = append(observed, event)
				}
				p.OnRequest = func(context.Context, string, json.RawMessage) (any, error) {
					observed = append(observed, "barrier")
					return nil, nil
				}
				in := strings.NewReader(`{"event":"first"}
{"event":"second"}
{"id":"n1","method":"barrier"}
`)
				done := make(chan error, 1)
				go func() { done <- p.Serve(t.Context(), in) }()
				synctest.Wait()
				if len(done) > 0 || len(observed) > 0 {
					t.Error("delivery passed an unfinished event")
				}
				want := []string{"first", "second"}
				if retire {
					p.Close(ErrClosed)
				} else {
					want = append(want, "barrier")
				}
				close(release)
				synctest.Wait()
				if err := <-done; err != io.EOF || !slices.Equal(observed, want) || len(p.running) != 0 {
					t.Errorf("received %v, serve %v, pending requests %d", observed, err, len(p.running))
				}
			})
		})
	}
}

func TestReadAheadAppliesBackpressureWithoutDroppingLargeEvents(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := newDispatchQueue()
		release, accepted := make(chan struct{}), make(chan struct{})
		var calls []int
		q.add(windowMax+1, func() { <-release; calls = append(calls, 1) })
		go func() {
			q.add(1, func() { calls = append(calls, 2) })
			close(accepted)
		}()
		synctest.Wait()
		select {
		case <-accepted:
			t.Error("read ahead exceeded the transport window")
		default:
		}
		close(release)
		<-accepted
		q.drain()
		if !slices.Equal(calls, []int{1, 2}) {
			t.Fatalf("deliveries %v", calls)
		}
	})
}
