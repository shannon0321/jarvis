package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestLaunchStartsOnlyALauncherThatEndedAgain(t *testing.T) {
	refused := errors.New("not signed in")
	for _, tc := range []struct {
		name     string
		takes    time.Duration // each launch
		outcomes []error       // of the launches in turn; the last one's from then on
		launches int
		took     time.Duration
		want     error
	}{
		{"it comes up", time.Second, []error{nil}, 1, time.Second, nil},
		{"it comes up the third time", time.Second, []error{&FailedLaunch{Err: refused}, &FailedLaunch{Err: refused}, nil}, 3, 7 * time.Second, nil},
		{"it never does", time.Second, []error{&FailedLaunch{Err: refused}}, 4, 10 * time.Second, refused},
		{"the CLI refused", time.Second, []error{refused}, 1, time.Second, refused},
		{"it is slow to end", 50 * time.Second, []error{&FailedLaunch{Err: refused}}, 3, SessionOpenTimeout, refused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				launches, begun := 0, time.Now()
				err := Launch(t.Context(), func(string, ...any) {}, "example", "s1", "work", func(ctx context.Context) error {
					launches++
					select {
					case <-time.After(tc.takes):
					case <-ctx.Done():
						if context.Cause(ctx) != ErrOpenTimeout {
							t.Errorf("the launch was ended by %v", context.Cause(ctx))
						}
					}
					return tc.outcomes[min(launches, len(tc.outcomes))-1]
				})
				if took := time.Since(begun); err != tc.want || launches != tc.launches || took != tc.took {
					t.Fatalf("%d launches in %s ended with %v, want %d in %s and %v", launches, took, err, tc.launches, tc.took, tc.want)
				}
			})
		})
	}
}

func TestAStoppedLaunchIsNotMadeAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		var logged []string
		launches, begun, gone := 0, time.Now(), errors.New("gone")
		time.AfterFunc(3*time.Second, stop) // after the second launch, in the pause that follows it
		err := Launch(ctx, func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }, "example", "s1", "work",
			func(context.Context) error {
				launches++
				return &FailedLaunch{Detail: "exit status 1", Err: gone}
			})
		if err != gone || launches != 2 || time.Since(begun) != 3*time.Second {
			t.Fatalf("%d launches in %s ended with %v", launches, time.Since(begun), err)
		}
		if want := `example: launcher "work" of session_id="s1" ended before the CLI's first frame, starting it again in 2s (2 of 3): exit status 1`; !slices.Contains(logged, want) {
			t.Fatalf("log = %q", logged)
		}
	})
}

func TestALaunchRefusalSaysThatNothingWasSent(t *testing.T) {
	for _, err := range []error{LaunchFailed("work", "exit status 1 after 1.2s"), LaunchTimedOut("work")} {
		refused, data := rpc.ErrorFrom(err), struct{ Delivered string }{}
		if refused == nil || refused.Code == "" || json.Unmarshal(refused.Data, &data) != nil || data.Delivered != "none" {
			t.Errorf("%#v", err)
		}
	}
}
