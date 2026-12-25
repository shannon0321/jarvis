package assistantrt

import (
	"bytes"
	"context"
	"io"
	"log"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestAwaitStartupUsesFirstOutputAndDoesNotTreatSlowHooksAsAnExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready, exited := make(chan struct{}), make(chan struct{})
		if got := AwaitStartup(ready, exited, time.Second); got != StillStarting {
			t.Fatalf("slow startup outcome = %v", got)
		}
		close(exited)
		if got := AwaitStartup(ready, exited, time.Second); got != ExitedBeforeStart {
			t.Fatalf("exit before output outcome = %v", got)
		}
		close(ready)
		if got := AwaitStartup(ready, exited, time.Second); got != Started {
			t.Fatalf("exit after output outcome = %v", got)
		}
	})
}

func TestStartupLogRetainsOnlyNormalizedTail(t *testing.T) {
	born := time.Unix(0, 0)
	var observed bytes.Buffer
	var startup StartupLog
	startup.Watch(io.NopCloser(strings.NewReader("filtered error\none\ntwo\nthree\nfour\nfive\n\x1b[31msix\x1b[0m\n")),
		nil, log.New(&observed, "", 0), "child", "launcher", born, func() time.Time {
			return born.Add(time.Second)
		}, func(line string) string {
			if line == "filtered error" {
				return ""
			}
			return line
		})
	if want := []string{"two", "three", "four", "five", "six"}; !slices.Equal(startup.Tail(), want) {
		t.Fatalf("startup tail = %v, want %v", startup.Tail(), want)
	}
	if strings.Contains(observed.String(), "filtered error") || !strings.Contains(observed.String(), "two | three | four | five | six") {
		t.Fatalf("invalid early-exit diagnostic: %q", observed.String())
	}
}

func TestReapWhileConnectedStopsSchedulingAtDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute+time.Second)
		defer cancel()
		ticks := 0
		ReapWhileConnected(ctx, func() { ticks++ })
		if ticks != 2 {
			t.Fatalf("scheduled %d sweeps, want 2", ticks)
		}
	})
}
