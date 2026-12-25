package assistantrt

import (
	"io"
	"time"
)

// Child is a spawned assistant's input stream and lifetime. Exited closes after the child is reaped.
type Child struct {
	Input  io.Closer
	PID    int
	Exited <-chan struct{}
}

// Shutdown ends assistant process groups and waits for the children to be reaped.
type Shutdown struct {
	stopGroup func(pid int, force bool) error
}

func NewShutdown(stopGroup func(int, bool) error) Shutdown {
	return Shutdown{stopGroup: stopGroup}
}

// Request closes input and terminates the child, with a delayed escalation for an unresponsive process.
func (s Shutdown) Request(child Child) {
	_ = child.Input.Close()
	if child.PID <= 0 {
		return
	}
	_ = s.stopGroup(child.PID, false)
	go func() {
		select {
		case <-child.Exited:
		case <-time.After(5 * time.Second):
			_ = s.stopGroup(child.PID, true)
		}
	}()
}

// Drain waits for graceful termination and then forces remaining groups to exit before the node can end.
func (s Shutdown) Drain(children []Child, grace, killWait time.Duration) int {
	var running []Child
	for _, child := range children {
		s.Request(child)
		if child.PID > 0 && child.Exited != nil {
			running = append(running, child)
		}
	}
	left := waitExited(running, grace)
	for _, child := range left {
		_ = s.stopGroup(child.PID, true)
	}
	return len(waitExited(left, killWait))
}

func waitExited(children []Child, within time.Duration) []Child {
	if len(children) == 0 {
		return nil
	}
	timer := time.NewTimer(within)
	defer timer.Stop()
	for i, child := range children {
		select {
		case <-child.Exited:
		case <-timer.C:
			var left []Child
			for _, candidate := range children[i:] {
				select {
				case <-candidate.Exited:
				default:
					left = append(left, candidate)
				}
			}
			return left
		}
	}
	return nil
}
