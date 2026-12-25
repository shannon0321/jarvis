package assistantrt

// RecoveryFailure preserves a result received during a recovery send or while the process is being handed over.
type RecoveryFailure struct {
	Text   string
	Kinds  []string
	Status int
}

// RecoverySchedule owns the send receipt and buffered result for one failed turn. The process owner serializes
// access along with the conversation binding.
type RecoverySchedule struct {
	active   bool
	current  *RecoveryAttempt
	finished bool
	pending  *RecoveryFailure
}

type RecoveryAttempt struct {
	done chan struct{}
}

func (s *RecoverySchedule) Active() bool { return s.active }
func (s *RecoverySchedule) Held() bool   { return s.active || s.pending != nil }

func (s *RecoverySchedule) Receipt() <-chan struct{} {
	if s.current == nil {
		return nil
	}
	return s.current.done
}

func (s *RecoverySchedule) Reserve() *RecoveryAttempt {
	s.active = true
	s.current = &RecoveryAttempt{done: make(chan struct{})}
	return s.current
}

func (s *RecoverySchedule) Release(attempt *RecoveryAttempt) {
	if s.current == attempt {
		s.current = nil
	}
}

// Dispatch closes the receipt after the worker publishes its final state and the owner releases its reservation.
func (a *RecoveryAttempt) Dispatch(work, release func()) {
	go func() {
		defer close(a.done)
		defer release()
		work()
	}()
}

func (s *RecoverySchedule) Buffer(result RecoveryFailure) {
	s.pending = &result
}

func (s *RecoverySchedule) BufferDuringHandoff(result RecoveryFailure) {
	s.Buffer(result)
	s.finished = false
}

func (s *RecoverySchedule) FinishDuringHandoff()      { s.finished = true }
func (s *RecoverySchedule) Pending() *RecoveryFailure { return s.pending }

func (s *RecoverySchedule) FinishSend() *RecoveryFailure {
	s.active = false
	result := s.pending
	s.pending = nil
	return result
}

func (s *RecoverySchedule) Stop() { s.active = false }

// Adopt resets the old sender's reservation and keeps its result for publication on the new connection.
func (s *RecoverySchedule) Adopt(busy bool) bool {
	if s.finished || (!busy && s.pending == nil) {
		return false
	}
	s.active, s.current = false, nil
	return true
}
