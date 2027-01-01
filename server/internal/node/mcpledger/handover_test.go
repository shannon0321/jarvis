package mcpledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/update"
)

func TestOriginalAttemptSurvivesManagerHandover(t *testing.T) {
	for _, phase := range []string{"verifying", "reverting"} {
		t.Run(phase, func(t *testing.T) {
			d := NewDrain()
			host := Host{Root: t.TempDir(), Machine: "box", Version: "candidate", UID: "device", Connection: d.Attach()}
			first := update.ManagerBinding{Resident: d.Generation, Connection: host.Connection, Version: host.Version}
			source := filepath.Join(host.Root, "releases", "hub", "source-state.json")
			if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
				t.Fatal(err)
			}
			pending := map[string]any{"epoch": 4, "phase": "verifying", "local_node": host.Machine, "resident": map[string]string{"version": host.Version, "uid": host.UID}, "changed": []string{"manager", "node"}, "handover_by": time.Now().Add(time.Second).UnixMilli()}
			stage := func() *Proof {
				raw, _ := json.Marshal(map[string]any{"pending": pending})
				if err := os.WriteFile(source, raw, 0600); err != nil {
					t.Fatal(err)
				}
				return d.Observe(host)
			}
			if stage() != nil || d.Armed() {
				t.Fatal("implicit preparation")
			}
			pending["manager_drain"] = first
			if p := stage(); p == nil || !p.Complete || p.Released {
				t.Fatalf("no sealed identity: %+v", p)
			}
			req := Intent{Attempt: attempt, Trace: "original-trace", Session: "caller", Name: "interaction_answer", Args: []byte(`{"interaction_id":"card-id","answer":"original-value"}`)}
			if _, err := d.Enter(host.Connection, req, true); !errors.Is(err, ErrHeld) {
				t.Fatalf("not retained: %v", err)
			}
			file := filepath.Join(host.Root, "manager-tools.sealed")
			data, err := os.ReadFile(file)
			if err != nil || bytes.Contains(data, []byte("original-value")) {
				t.Fatalf("missing encrypted intent: %v", err)
			}
			stored, err := OpenHandover(host.Root, 4, d.Generation)
			if err != nil {
				t.Fatal(err)
			}
			if state, err := stored.Record(req, ""); err != nil || state != Held {
				t.Fatalf("retained=%s err=%v", state, err)
			}
			for _, which := range []string{"name", "trace", "session", "args"} {
				other := req
				switch which {
				case "name":
					other.Name = "task_review"
				case "trace":
					other.Trace = "different"
				case "session":
					other.Session = "different"
				case "args":
					other.Args = []byte("{}")
				}
				if _, err := d.Enter(host.Connection, other, true); !errors.Is(err, ErrReused) {
					t.Fatalf("rebound %s", which)
				}
			}
			pending["phase"] = phase
			host.Connection = d.Attach()
			pending["manager_release"] = first
			if p := stage(); p == nil || p.Released || !p.Complete || len(p.Receipts) != 1 || p.Receipts[0].State != Held {
				t.Fatalf("stale grant %+v", p)
			}
			pending["manager_release"] = update.ManagerBinding{Resident: d.Generation, Connection: host.Connection}
			if p := stage(); p == nil || !p.Released {
				t.Fatal("fresh pair did not release")
			}
			call, err := d.Enter(host.Connection, req, true)
			if err != nil || call.Prior {
				t.Fatalf("original lost prior state: %v", err)
			}
			if err := call.Dispatch(); err != nil {
				t.Fatal(err)
			}
			call.Finish()
			if p := stage(); p == nil || len(p.Receipts) != 1 || p.Receipts[0].State != Uncertain {
				t.Fatalf("uncertain outcome hidden: %+v", p)
			}
			prior, err := d.Enter(host.Connection, req, true)
			if err != nil || !prior.Prior {
				t.Fatalf("uncertain operation offered as fresh: %v", err)
			}
			prior.State = Completed
			prior.Finish()
			p := stage()
			if !p.Complete || !p.Released || len(p.Receipts) != 1 || p.Receipts[0] != (Receipt{req.Attempt, req.Trace, req.Session, Completed}) {
				t.Fatalf("wrong terminal receipt: %+v", p)
			}
			pending["resident_settled"] = true
			if p := stage(); p == nil || !p.Settled {
				t.Fatal("terminal release not acknowledged")
			}
			pending["phase"] = "rollback_blocked"
			delete(pending, "manager_release")
			if p := stage(); p == nil || !p.Settled || !p.Released {
				t.Fatal("terminal release was revoked")
			}
			live, err := d.Enter(host.Connection, Intent{Name: "cli"}, false)
			if err != nil {
				t.Fatal(err)
			}
			live.Finish()
		})
	}
}

type suspendedHold struct {
	receiptStore
	started, write chan struct{}
}

func (s suspendedHold) Record(in Intent, state string) (string, error) {
	if state == Held {
		close(s.started)
		<-s.write
	}
	return s.receiptStore.Record(in, state)
}

func TestReceiptReservedBeforeRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewDrain()
		h := Host{Root: t.TempDir(), UID: "unit", Machine: "box", Version: "candidate", Connection: d.Attach()}
		file := filepath.Join(h.Root, "releases", "hub", "source-state.json")
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		pin := update.ManagerBinding{Resident: d.Generation, Connection: h.Connection, Version: h.Version}
		pending := map[string]any{"epoch": 1, "changed": []string{"manager"}, "local_node": h.Machine, "resident": map[string]string{"uid": h.UID, "version": h.Version}, "manager_drain": pin, "phase": "reverting", "handover_by": time.Now().Add(time.Second).UnixMilli()}
		observe := func() *Proof {
			data, _ := json.Marshal(map[string]any{"pending": pending})
			if err := os.WriteFile(file, data, 0600); err != nil {
				t.Fatal(err)
			}
			return d.Observe(h)
		}
		if p := observe(); p == nil || !p.Complete || p.Released {
			t.Fatal("missing last pre-release proof")
		}
		req := Intent{Attempt: "attempt-race", Trace: "trace-race", Session: "original", Name: "interaction_answer"}
		// Pause Record itself after admission, without blocking lifecycle metadata.
		store := suspendedHold{d.current.journal, make(chan struct{}), make(chan struct{})}
		d.current.journal = store
		done := make(chan error, 1)
		go func() { _, err := d.Enter(h.Connection, req, true); done <- err }()
		<-store.started
		pending["manager_release"] = pin
		release := observe()
		if !release.Released || release.Complete {
			t.Error("release missed the reserved original")
		}
		joined := make(chan *Call, 1)
		go func() {
			call, err := d.Enter(h.Connection, req, true)
			if err != nil {
				t.Error(err)
			}
			joined <- call
		}()
		synctest.Wait()
		if len(joined) != 0 {
			t.Error("same attempt escaped before its original hold was recorded")
		}
		other := Intent{Attempt: "new-attempt", Trace: "next", Session: "other", Name: "example"}
		newWork, err := d.Enter(h.Connection, other, false)
		if err != nil {
			t.Fatal(err)
		}
		close(store.write)
		if !errors.Is(<-done, ErrHeld) {
			t.Fatal("lost hold")
		}
		after := observe()
		if !after.Complete || len(after.Receipts) != 1 || after.Receipts[0].State != Held || after.Receipts[0].Attempt != req.Attempt {
			t.Fatalf("original missing behind unrelated traffic: %+v", after)
		}
		resumed := <-joined
		if resumed == nil || resumed.Prior {
			t.Fatal("retained attempt lost")
		}
		if err := resumed.Dispatch(); err != nil {
			t.Fatal(err)
		}
		resumed.State = Completed
		resumed.Finish()
		settled := observe()
		if !settled.Complete || len(settled.Receipts) != 1 || settled.Receipts[0].State != Completed {
			t.Fatalf("not reconciled: %+v", settled)
		}
		t.Logf("release complete=%t after hold=%s reconciled=%s unrelated_active=1", release.Complete, after.Receipts[0].State, settled.Receipts[0].State)
		newWork.Finish()
		h.Connection = d.Attach()
		if err := os.WriteFile(file, []byte(`{"epoch":1,"active":{"roles":{"manager":{"version":"old"}}}}`), 0600); err != nil {
			t.Fatal(err)
		}
		if d.Observe(h) != nil || d.Armed() {
			t.Fatal("settled drain survived a terminal source epoch and fresh attach")
		}
	})
}

// A resident can observe the next source transaction without observing the
// intermediate state. Neither a legacy reply nor new traffic belongs to the
// previous transaction's list of retained attempts.
func TestDrainAcrossSourceEpochs(t *testing.T) {
	for _, test := range []string{"anonymous", "refusal", "next_epoch"} {
		t.Run(test, func(t *testing.T) {
			d := NewDrain()
			h := Host{Root: t.TempDir(), Machine: "box", Version: "node", UID: "dev", Connection: d.Attach()}
			path := filepath.Join(h.Root, "releases", "hub", "source-state.json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			pin := update.ManagerBinding{Resident: d.Generation, Connection: h.Connection, Version: h.Version}
			p := map[string]any{"epoch": 1, "changed": []string{"manager"}, "local_node": h.Machine, "resident": map[string]string{"uid": h.UID, "version": h.Version}, "manager_drain": pin, "phase": "reverting"}
			observe := func() *Proof {
				data, _ := json.Marshal(map[string]any{"pending": p})
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
				return d.Observe(h)
			}
			if test == "anonymous" {
				old, err := d.Enter(h.Connection, Intent{Name: "cli"}, false)
				if err != nil {
					t.Fatal(err)
				}
				if x := observe(); x == nil || x.Complete {
					t.Fatal("lost in-flight legacy reply")
				}
				old.Finish()
				if x := observe(); x == nil || !x.Complete || len(x.Receipts) != 0 {
					t.Fatalf("anonymous work poisoned enrollment: %+v", x)
				}
			}
			if x := observe(); x == nil || !x.Complete {
				t.Fatal("no seal")
			}
			req := Intent{Attempt: attempt, Trace: "trace", Session: "session", Name: "example"}
			if test == "refusal" {
				if _, err := d.Enter(h.Connection, req, false); !errors.Is(err, ErrHeld) {
					t.Fatal(err)
				}
			}
			p["manager_release"] = pin
			if x := observe(); x == nil || !x.Released {
				t.Fatal("no release")
			}
			if test == "refusal" {
				for n := range 3 {
					c, err := d.Enter(h.Connection, req, false)
					if err != nil {
						t.Fatal(err)
					}
					if c.Prior != (n == 2) {
						t.Fatalf("dispatch %d prior=%v", n, c.Prior)
					}
					if err := c.Dispatch(); err != nil {
						t.Fatal(err)
					}
					if n != 1 {
						c.NotSent()
					}
					c.Finish()
				}
				if x := observe(); len(x.Receipts) != 1 || x.Receipts[0].State != Uncertain {
					t.Fatalf("overwrote prior unknown: %+v", x)
				}
			}
			if test == "next_epoch" {
				p["epoch"] = 2
				delete(p, "manager_drain")
				delete(p, "manager_release")
				if x := observe(); x != nil {
					t.Fatal("untargeted epoch armed")
				}
				p["manager_drain"] = pin
				if x := observe(); x == nil || !x.Complete || x.Epoch != 2 || x.Released {
					t.Fatalf("next transaction lost: %+v", x)
				}
			}
		})
	}
}

func TestAbandonedHeldReceiptsSettleOnlyOnRevertingAndNeverWhenUncertain(t *testing.T) {
	d := NewDrain()
	h := Host{Root: t.TempDir(), Machine: "box", Version: "node", UID: "dev", Connection: d.Attach()}
	path := filepath.Join(h.Root, "releases", "hub", "source-state.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	pin := update.ManagerBinding{Resident: d.Generation, Connection: h.Connection, Version: h.Version}
	p := map[string]any{"epoch": 1, "changed": []string{"manager"}, "local_node": h.Machine,
		"resident": map[string]string{"uid": h.UID, "version": h.Version}, "manager_drain": pin, "phase": "verifying"}
	observe := func() *Proof {
		data, _ := json.Marshal(map[string]any{"pending": p})
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return d.Observe(h)
	}
	if x := observe(); x == nil || !x.Complete {
		t.Fatal("missing initial seal")
	}
	heldReq := Intent{Attempt: "held-abandoned", Trace: "t1", Session: "s1", Name: "todo_get"}
	if _, err := d.Enter(h.Connection, heldReq, true); !errors.Is(err, ErrHeld) {
		t.Fatalf("expected ErrHeld, got %v", err)
	}
	// Forward verifying must NOT settle while a held receipt remains unretried.
	h.Connection = d.Attach()
	p["manager_release"] = update.ManagerBinding{Resident: d.Generation, Connection: h.Connection}
	p["resident_settled"] = true
	if x := observe(); x == nil || !x.Released || x.Settled {
		t.Fatalf("verifying settled with held receipt: %+v", x)
	}
	// Reverting with an uncertain receipt must STILL refuse settlement.
	p["phase"] = "reverting"
	uncertainReq := Intent{Attempt: "uncertain-call", Trace: "t2", Session: "s2", Name: "task_review"}
	p["resident_settled"] = false
	delete(p, "manager_release")
	if x := observe(); x == nil || x.Released {
		t.Fatalf("expected unreleased before uncertain hold: %+v", x)
	}
	if _, err := d.Enter(h.Connection, uncertainReq, true); !errors.Is(err, ErrHeld) {
		t.Fatalf("expected ErrHeld on uncertainReq, got %v", err)
	}
	p["manager_release"] = update.ManagerBinding{Resident: d.Generation, Connection: h.Connection}
	if x := observe(); x == nil || !x.Released {
		t.Fatalf("expected released: %+v", x)
	}
	c, err := d.Enter(h.Connection, uncertainReq, true)
	if err != nil {
		t.Fatalf("re-enter uncertainReq: %v", err)
	}
	if err := c.Dispatch(); err != nil {
		t.Fatal(err)
	}
	c.Finish()
	p["resident_settled"] = true
	if x := observe(); x == nil || x.Settled {
		t.Fatalf("reverting settled with uncertain receipt: %+v", x)
	}
	// Complete the uncertain receipt; now only the abandoned never-dispatched Held receipt remains.
	c2, err := d.Enter(h.Connection, uncertainReq, true)
	if err != nil || !c2.Prior {
		t.Fatalf("re-enter prior uncertain: err=%v call=%+v", err, c2)
	}
	c2.State = Completed
	c2.Finish()
	if x := observe(); x == nil || !x.Settled {
		t.Fatalf("reverting failed to settle with only abandoned held + completed: %+v", x)
	}
	// Late retry of an abandoned Held attempt after settlement runs detached (fresh, never poisoning settled ledger).
	lateHeld, err := d.Enter(h.Connection, heldReq, true)
	if err != nil || lateHeld.Prior {
		t.Fatalf("late retry of settled held failed: err=%v call=%+v", err, lateHeld)
	}
	if err := lateHeld.Dispatch(); err != nil {
		t.Fatal(err)
	}
	lateHeld.Finish()
	if x := observe(); x == nil || !x.Settled {
		t.Fatalf("late retry of settled held poisoned ledger: %+v", x)
	}
	// Clearing pending retires the settled drain cleanly so future MCP traffic is unblocked.
	if err := os.WriteFile(path, []byte(`{"epoch":1,"active":{"roles":{"manager":{"version":"old"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if x := d.Observe(h); x != nil || d.Armed() {
		t.Fatalf("settled reverting drain did not retire: proof=%+v armed=%v", x, d.Armed())
	}
	// Subsequent Manager handover (epoch 2) opens cleanly without hitting "previous tool handover is unresolved".
	h.Connection = d.Attach()
	pin2 := update.ManagerBinding{Resident: d.Generation, Connection: h.Connection, Version: h.Version}
	p2 := map[string]any{"epoch": 2, "changed": []string{"manager"}, "local_node": h.Machine,
		"resident": map[string]string{"uid": h.UID, "version": h.Version}, "manager_drain": pin2, "phase": "verifying"}
	raw2, _ := json.Marshal(map[string]any{"pending": p2})
	if err := os.WriteFile(path, raw2, 0600); err != nil {
		t.Fatal(err)
	}
	if x := d.Observe(h); x == nil || !x.Complete || x.Epoch != 2 || len(x.Receipts) != 0 {
		t.Fatalf("epoch 2 failed to open after settled reverting epoch 1: %+v", x)
	}
}
