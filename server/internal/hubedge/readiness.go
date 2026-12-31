package hubedge

import (
	"os"
	"time"
)

// Listening opens the transport for the Manager handshake. Older edges know
// only ready, so the slot itself also fences the foreground HTTP handlers.
func (s *Slot) Listening() {
	s.send(Msg{T: MsgReady, Admission: true})
}

// Admitted binds foreground readiness to this process and one Manager join.
func (s *Slot) Admitted(version string, since time.Time) {
	s.mu.Lock()
	s.serving = true
	s.mu.Unlock()
	s.send(Msg{T: MsgAdmitted, PID: os.Getpid(), Version: version, ManagerSince: since.UnixNano()})
}
