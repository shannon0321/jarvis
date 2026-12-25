package hubcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/update"
)

// A hub that ran as persona-hub is started again as persona-hub (Pending.Run), with its own arguments.
func TestRestartHubAsPersonaHub(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	t.Setenv("XPC_SERVICE_NAME", "")
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	run := filepath.Join(dir, "persona-hub")
	if err := os.WriteFile(run, []byte("#!/bin/sh\necho \"$0 $@\" > "+started+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "personad")
	if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := restartHub(update.Pending{Target: target, Run: run, Args: []string{run, "run"}}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(started); err == nil {
			if string(b) != run+" run\n" {
				t.Fatalf("started %q", b)
			}
			return
		}
	}
	t.Fatal("persona-hub was not started")
}

// standInHub makes pid this process's parent, as the hub is the watchdog's, until gone is closed.
func standInHub(t *testing.T, pid int, gone <-chan struct{}) {
	old := hubIsParent
	hubIsParent = func(p int) bool {
		select {
		case <-gone:
			return false
		default:
			return p == pid
		}
	}
	t.Cleanup(func() { hubIsParent = old })
}

// recordSignals records what stopHub sends, and still sends it.
func recordSignals(t *testing.T) func() []os.Signal {
	var mu sync.Mutex
	var sent []os.Signal
	old := signalHub
	signalHub = func(p *os.Process, sig os.Signal) error {
		mu.Lock()
		sent = append(sent, sig)
		mu.Unlock()
		return old(p, sig)
	}
	t.Cleanup(func() { signalHub = old })
	return func() []os.Signal {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}
}

// startProcess starts a process that ignores SIGTERM (ready once it does) and reaps it when it exits.
func startProcess(t *testing.T) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command("sh", "-c", `trap "" TERM; : > "$1"; exec sleep 60`, "sh", ready)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-exited })
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			return cmd, exited
		}
		if time.Now().After(deadline) {
			t.Fatal("the stand-in process did not start")
		}
	}
}

func alive(exited <-chan struct{}) bool {
	select {
	case <-exited:
		return false
	case <-time.After(100 * time.Millisecond):
		return true
	}
}

// The hub exits on SIGTERM and another process takes its pid before the grace period is over: the watchdog is no
// longer the hub's child, and the process now holding the pid is left alone.
func TestStopHubLeavesAProcessThatTookThePid(t *testing.T) {
	sent := recordSignals(t)
	other, exited := startProcess(t) // stands in for the process that took the pid; ignores SIGTERM
	termed := make(chan struct{})
	standInHub(t, other.Process.Pid, termed)
	old := signalHub
	signalHub = func(p *os.Process, sig os.Signal) error {
		err := old(p, sig)
		if sig == syscall.SIGTERM {
			close(termed) // the hub went: this process has another parent now
		}
		return err
	}
	stopHub(other.Process.Pid, 200*time.Millisecond, 10*time.Millisecond)
	if got := sent(); !slices.Equal(got, []os.Signal{syscall.SIGTERM}) {
		t.Fatalf("sent %v, want SIGTERM only", got)
	}
	if !alive(exited) {
		t.Fatal("the process that took the hub's pid was killed")
	}
}

// The hub had already exited when the watchdog gave up on it: nothing is signalled, whoever has its pid now.
func TestStopHubSignalsNothingOnceTheHubIsGone(t *testing.T) {
	sent := recordSignals(t)
	other, exited := startProcess(t)
	gone := make(chan struct{})
	close(gone)
	standInHub(t, other.Process.Pid, gone)
	stopHub(other.Process.Pid, 200*time.Millisecond, 10*time.Millisecond)
	if got := sent(); len(got) != 0 {
		t.Fatalf("sent %v to a process that is not the hub", got)
	}
	if !alive(exited) {
		t.Fatal("the process that took the hub's pid was killed")
	}
}
