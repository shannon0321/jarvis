package assistant

import (
	"context"
	"errors"
	"testing"
	"time"
)

// delegationMachineTrust gives s devices with machine at trust. The environment's todo link started a token send to
// the machine, which reads s.devs (#6545): the devices are swapped only once that send is done.
func delegationMachineTrust(t *testing.T, s *Service, machine, trust string) {
	t.Helper()
	tokenSendDone(t, s, machine)
	d := newFleetDevs()
	d.add(machine, "Computer").trust = trust
	s.devs = d
}

// tokenSendDone waits until no todo-token send to machine runs (syncTodoTokens). The send clears sending under ts.mu
// after its last read, so what the test writes next comes after it.
func tokenSendDone(t *testing.T, s *Service, machine string) {
	t.Helper()
	ts := s.tokenSyncOf(machine)
	deadline := time.Now().Add(5 * time.Second)
	for {
		ts.mu.Lock()
		sending := ts.sending
		ts.mu.Unlock()
		if !sending {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the todo-token send to %s did not end", machine)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAssistantStartRefusesWorkBeforePreparing(t *testing.T) {
	for _, guest := range []bool{false, true} {
		f := newFakeHub().withMachine()
		s := newStorelessService(t, f)
		delegationMachineTrust(t, s, "server", "work")
		p := StartParams{Text: "Private request", Untitled: true, MachineID: "server"}
		if guest {
			p.GuestTools = []string{}
		}
		if _, err := s.Start(context.Background(), p); !errors.Is(err, errWorkAssistant) {
			t.Fatalf("guest=%v: start error = %v", guest, err)
		}
		if _, err := s.prepareSpace(context.Background(), "server", ""); !errors.Is(err, errWorkAssistant) {
			t.Fatalf("prepare error = %v", err)
		}
		if len(f.prepared) != 0 || len(f.guestPrepared) != 0 || f.made != 0 {
			t.Fatalf("guest=%v: private instructions reached work computer", guest)
		}
	}
}
