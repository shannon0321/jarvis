package nodeupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	running := &Manager{exe: m.exe, version: "next", signing: k.resolve, logf: (&signLog{}).logf, startWatch: func(string, string, string) error { return nil }}
	if err := running.recover(); err != nil {
		t.Fatal(err)
	}
	if signed, err := running.SignInstalled(t.Context()); err != nil || signed || k.signed.Load() != 0 {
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
	keeps             bool
	signed            atomic.Int32
	signErr, checkErr error
}

func (k *keptSigner) Accepts(context.Context, string) bool              { return k.keeps }
func (k *keptSigner) CheckUpdate(context.Context, string, string) error { return k.checkErr }
func (k *keptSigner) Sign(context.Context, string) error {
	k.signed.Add(1)
	return k.signErr
}
func (k *keptSigner) resolve() (Signer, error) { return k, nil }

// A signature the signer keeps (a release's, under the Mac's own certificate) is never replaced at start.
func TestSignInstalledLeavesAKeptSignature(t *testing.T) {
	m, _, _ := testManager(t)
	k := &keptSigner{keeps: true}
	m.signing, m.logf = k.resolve, (&signLog{}).logf
	if signed, err := m.SignInstalled(t.Context()); err != nil || signed || k.signed.Load() != 0 {
		t.Fatalf("signed %d times a build that keeps its signature", k.signed.Load())
	}
	k.keeps = false
	if signed, err := m.SignInstalled(t.Context()); err != nil || !signed || k.signed.Load() != 1 {
		t.Fatalf("signed %d times a build that does not meet the setting, want once", k.signed.Load())
	}
}

// A failed commit must not reach the watchdog, alter the upload, or schedule
// activation. Repairing the identity lets the same upload proceed.
func TestSigningFailureKeepsTheInstalledNodeAndRetryableUpload(t *testing.T) {
	m, data, restarts := testManager(t)
	before := hash(t, m.exe)
	id := receive(t, m, data, spec(data, "next"))
	blocked := errors.New("certificate unavailable")
	k := &keptSigner{}
	for _, failure := range []string{"setup", "keychain", "changed requirement", "changed publisher"} {
		m.signing = k.resolve
		switch failure {
		case "setup":
			m.signing = func() (Signer, error) { return nil, blocked }
		case "keychain":
			k.signErr = blocked
		case "changed requirement":
			k.signErr, k.checkErr = nil, blocked
		case "changed publisher":
			k.keeps = true
		}
		if res, err := m.Commit(t.Context(), id, nil); err == nil || res.Accepted || !strings.Contains(err.Error(), blocked.Error()) {
			t.Fatalf("%s: got %+v, %v", failure, res, err)
		}
		m.ResponseWritten(id)
		if hash(t, m.exe) != before || updatePending(m.exe) || restarts.Load() != 0 || hash(t, m.upload.Path) != m.upload.Spec.SHA256 {
			t.Fatalf("%s: failed signing changed the installation or upload", failure)
		}
		stages, err := filepath.Glob(filepath.Join(filepath.Dir(m.exe), ".node-update-stage-*"))
		if err != nil || len(stages) != 1 || stages[0] != m.upload.Path {
			t.Fatalf("%s: unexpected stages %v, %v", failure, stages, err)
		}
	}
	k.keeps, k.checkErr = false, nil
	if res, err := m.Commit(t.Context(), id, nil); err != nil || !res.Accepted {
		t.Fatalf("retry: %+v, %v", res, err)
	}
	if k.signed.Load() != 3 {
		t.Fatalf("expected one signing per unsigned attempt, got %d", k.signed.Load())
	}
}

func TestSupervisorWaitsForTheSignedInstallation(t *testing.T) {
	k := &keptSigner{}
	var signing Signing = k.resolve
	if signing.Ready(t.Context(), "node") {
		t.Fatal("runner admitted before signing")
	}
	k.keeps = true
	if !signing.Ready(t.Context(), "node") || k.signed.Load() != 0 {
		t.Fatal("supervisor must accept the verified signature without signing again")
	}
	var setupErr error = os.ErrPermission
	signing = func() (Signer, error) { return k, setupErr }
	if signing.Ready(t.Context(), "node") {
		t.Fatal("broken setup treated as opt-out")
	}
	setupErr = nil
	if !signing.Ready(t.Context(), "node") {
		t.Fatal("a repaired keychain left the same signed installation blocked")
	}
	signing = func() (Signer, error) { return nil, nil }
	if !signing.Ready(t.Context(), "node") {
		t.Fatal("explicit opt-out blocked the service")
	}
}
