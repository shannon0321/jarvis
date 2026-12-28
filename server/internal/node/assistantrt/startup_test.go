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

// A child that printed its first line and exited at once had started: its exit is told after that line was read. One whose
// output a descendant still holds is told after a short wait, and the pipe is closed.
func TestAnExitIsToldAfterTheOutputBeforeIt(t *testing.T) {
	for _, held := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			r, w := io.Pipe()
			pipes := ProcessPipes{Stdout: r}
			ready, read, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(read)
				time.Sleep(100 * time.Millisecond) // the reader's turn comes after the exit
				line := make([]byte, 16)
				if n, _ := r.Read(line); n > 0 {
					close(ready)
				}
				_, _ = io.Copy(io.Discard, r)
			}()
			go func() {
				_, _ = w.Write([]byte("{}\n"))
				if !held {
					_ = w.Close()
				}
			}()
			var live LiveProcesses[*finishedChild]
			child, start := &finishedChild{}, time.Now()
			live.WatchExit(child, child, exited, func() { pipes.FinishOutput(read) }, func() {})
			if got := AwaitStartup(ready, exited, time.Minute); got != Started {
				t.Fatalf("held=%v: a child that had printed its first line is %v", held, got)
			}
			<-exited
			if waited := time.Since(start); waited > time.Second {
				t.Fatalf("held=%v: its exit was told after %v", held, waited)
			}
			<-read // the pipe is closed: no reader is left behind
		})
	}
}

type finishedChild struct{}

func (*finishedChild) Wait() error          { return nil }
func (*finishedChild) BusyForRestart() bool { return false }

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
