package assistantrt

import (
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestDrainEscalatesOnlyGroupsThatHaveNotExited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, second := make(chan struct{}), make(chan struct{})
		var signals []int
		shutdown := NewShutdown(func(pid int, force bool) error {
			if force {
				signals = append(signals, -pid)
				if pid == 2 {
					close(second)
				}
				return nil
			}
			signals = append(signals, pid)
			if pid == 1 {
				close(first)
			}
			return nil
		})
		children := []Child{
			{Input: io.NopCloser(strings.NewReader("")), PID: 1, Exited: first},
			{Input: io.NopCloser(strings.NewReader("")), PID: 2, Exited: second},
		}
		if left := shutdown.Drain(children, time.Second, time.Second); left != 0 {
			t.Fatalf("%d children still running", left)
		}
		if !slices.Equal(signals, []int{1, 2, -2}) {
			t.Fatalf("signals = %v, want [1 2 -2]", signals)
		}
	})
}
