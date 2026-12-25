package nodeupdate

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// signLog collects what the manager logs about signing.
type signLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *signLog) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

// An update that a node without a signer installed is signed once it is confirmed: not before, while the update owns
// the program.
func TestAConfirmedUpdateIsSignedByItsOwnNode(t *testing.T) {
	m, data, _ := testManager(t)
	id := receive(t, m, data, spec(data, "next"))
	if _, err := m.Commit(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	k := &keptSigner{}
	running := &Manager{exe: m.exe, version: "next", signer: k, logf: (&signLog{}).logf, startWatch: func(string, string, string) error { return nil }}
	if err := running.recover(); err != nil {
		t.Fatal(err)
	}
	if running.SignInstalled(context.Background()) || k.signed.Load() != 0 {
		t.Fatalf("signed %d times while the update awaits confirmation", k.signed.Load())
	}
	if err := running.Confirm("next"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); k.signed.Load() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the confirmed update was never signed")
		}
	}
	running.mu.Lock() // the signing holds it until it is done
	defer running.mu.Unlock()
	if k.signed.Load() != 1 {
		t.Fatalf("signed %d times", k.signed.Load())
	}
}

// keptSigner meets nothing; keeps says it leaves the installed program's signature alone.
type keptSigner struct {
	keeps  bool
	signed atomic.Int32
}

func (k *keptSigner) Meets(context.Context, string) bool { return false }
func (k *keptSigner) Keeps(context.Context, string) bool { return k.keeps }
func (k *keptSigner) Sign(context.Context, string) error {
	k.signed.Add(1)
	return nil
}
func (k *keptSigner) AdHoc(context.Context, string) error { return nil }

// A signature the signer keeps (a release's, under the Mac's own certificate) is never replaced at start.
func TestSignInstalledLeavesAKeptSignature(t *testing.T) {
	m, _, _ := testManager(t)
	k := &keptSigner{keeps: true}
	m.signer, m.logf = k, (&signLog{}).logf
	if m.SignInstalled(context.Background()) || k.signed.Load() != 0 {
		t.Fatalf("signed %d times a build that keeps its signature", k.signed.Load())
	}
	k.keeps = false
	if !m.SignInstalled(context.Background()) || k.signed.Load() != 1 {
		t.Fatalf("signed %d times a build that does not meet the setting, want once", k.signed.Load())
	}
}
