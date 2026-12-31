package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
)

const liveID = "a1234567-1234-4234-8234-123456789abc"

// driverRunner crosses the generation wire with the real drivers. Force the
// single-session path even for fixtures without a subprocess.
type driverRunner struct {
	driver      harness.Generation
	conn        runnergen.Conn
	before      func(string)
	lose        string
	unreachable bool
	drop        string
}

func (r *driverRunner) Conn() runnergen.Conn            { return r.conn }
func (r *driverRunner) SetDrain(s runnergen.DrainState) { r.conn.Drain = s }
func (r *driverRunner) Owns(id string) bool             { held, _ := r.driver.Held(); return held == 1 }
func (r *driverRunner) Quiet() ([]string, []string) {
	if r.Owns(liveID) {
		return []string{liveID}, nil
	}
	return nil, nil
}
func (r *driverRunner) Call(_ context.Context, method string, params, out any) error {
	if r.before != nil {
		r.before(method)
	}
	if method == r.drop || r.unreachable && method == "runtime.ownership" {
		return context.DeadlineExceeded
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	result, err := harness.GenerationCall(r.driver, method, raw)
	if err != nil {
		return err
	}
	if r.lose == method {
		r.lose = ""
		return context.DeadlineExceeded
	}
	if out == nil {
		return nil
	}
	raw, err = json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func TestLiveTransfer(t *testing.T) {
	t.Parallel()
	for kind, newDriver := range map[string]func() harness.Generation{
		"agy": func() harness.Generation {
			return agyruntime.NewRuntime(agyruntime.RuntimeConfig{State: filepath.Join(t.TempDir(), "state")})
		},
		"claude": func() harness.Generation { return claude.NewRuntime(claude.Config{}) },
		"codex":  func() harness.Generation { return codex.NewRuntime(codex.Config{}) },
	} {
		t.Run(kind, func(t *testing.T) {
			for _, fault := range []string{"deploy-rollback", "undrain", "drain", "journal", "commit", "cleanup", "seal-reply", "adopt-reply", "unconfirmed-adoption", "release-reply"} {
				t.Run(fault, func(t *testing.T) {
					path := filepath.Join(t.TempDir(), "epochs")
					old := &driverRunner{driver: newDriver(), conn: runnergen.Conn{Kind: kind, Born: time.Unix(1, 0), Serial: 4, Outdated: true}}
					next := &driverRunner{driver: newDriver(), conn: runnergen.Conn{Kind: kind, Born: time.Unix(2, 0), Serial: 2}}
					record, _ := json.Marshal(map[string]string{"session_id": liveID, "thread": "thread", "agy_conversation": "conversation", "title": "kept", "launcher": kind})
					if err := old.driver.Adopt(liveID, record); err != nil {
						t.Fatal(err)
					}
					runners := []runnergen.Runner{old, next}
					c := &runnergen.Coordinator{Moves: runnergen.Open(path)}
					var releases, takebacks, queries int
					old.before = func(method string) {
						if method == "runtime.adopt" {
							takebacks++
						}
						if method == "runtime.release" {
							releases++
							disk := runnergen.Open(path)
							if disk.Epoch(liveID) != 1 || disk.Unfinished()[liveID] == nil || !next.Owns(liveID) {
								t.Error("source release before durable commit and successor acceptance")
							}
						}
					}
					next.before = func(method string) {
						if method == "runtime.ownership" {
							queries++
						}
					}
					switch fault {
					case "undrain":
						next.driver.Drain(true)
						next.conn.Drain = runnergen.Draining
						next.lose = "runtime.drain"
					case "drain":
						old.lose = "runtime.drain"
					case "journal", "commit", "cleanup":
						// A directory at the destination forces atomic rename to fail.
						// Keep the preceding journal so recovery sees exactly that phase.
						deny := func() {
							if fault != "journal" {
								if err := os.Rename(path, path+".kept"); err != nil {
									t.Fatal(err)
								}
							}
							if err := os.Mkdir(path, 0700); err != nil {
								t.Fatal(err)
							}
						}
						if fault == "journal" {
							deny()
						} else {
							prior := old.before
							old.before = func(method string) {
								prior(method)
								if method == "runtime.seal" && fault == "commit" || method == "runtime.release" && fault == "cleanup" {
									deny()
									old.before = prior
								}
							}
						}
					case "seal-reply":
						old.lose = "runtime.seal"
					case "unconfirmed-adoption":
						next.unreachable = true
						next.lose = "runtime.adopt"
					case "adopt-reply":
						next.lose = "runtime.adopt"
					case "release-reply":
						old.lose = "runtime.release"
					}
					c.Pass(t.Context(), runners)
					if fault == "commit" || fault == "cleanup" {
						if err := os.Remove(path); err != nil {
							t.Fatal(err)
						}
						if err := os.Rename(path+".kept", path); err != nil {
							t.Fatal(err)
						}
					}
					if fault == "undrain" || fault == "drain" || fault == "journal" {
						if _, draining := old.driver.Held(); fault == "undrain" && draining {
							t.Error("the only confirmed runner was drained")
						}
						if releases != 0 || !old.Owns(liveID) || next.Owns(liveID) || c.Moves.Epoch(liveID) != 0 || len(c.Moves.Unfinished()) != 0 {
							t.Fatalf("refusal: releases %d source %v target %v epoch %d", releases, old.Owns(liveID), next.Owns(liveID), c.Moves.Epoch(liveID))
						}
						return
					}
					if takebacks != 0 || fault == "adopt-reply" && queries == 0 {
						t.Errorf("takebacks %d ownership queries %d", takebacks, queries)
					}
					if fault == "commit" || fault == "cleanup" || fault == "seal-reply" || fault == "unconfirmed-adoption" || fault == "release-reply" {
						if !errors.Is(c.Moves.Wait(t.Context(), liveID, 0), runnergen.ErrMoving) || runnergen.Open(path).Unfinished()[liveID] == nil {
							t.Fatal("unfinished handoff lost its fence")
						}
						if fault == "commit" || fault == "seal-reply" {
							if !old.Owns(liveID) || releases != 0 || c.Moves.Epoch(liveID) != 0 {
								t.Fatal("commit failed after destructive release")
							}
						}
					}
					c = &runnergen.Coordinator{Moves: runnergen.Open(path)}
					if fault == "unconfirmed-adoption" {
						old.conn.Outdated = false
						c.Pass(t.Context(), []runnergen.Runner{old})
						if takebacks != 0 || !c.Moves.Moving(liveID) {
							t.Fatal("an unobserved target surrendered its writer lease")
						}
						old.conn.Outdated = true
						next.unreachable = false
					}
					c.Pass(t.Context(), runners)
					if old.Owns(liveID) || !next.Owns(liveID) || runnergen.Open(path).Epoch(liveID) != 1 || len(c.Moves.Unfinished()) != 0 {
						t.Fatalf("deploy: source %v target %v epoch %d", old.Owns(liveID), next.Owns(liveID), c.Moves.Epoch(liveID))
					}
					checkWriter(t, c, next, old, 1)
					old.conn.Outdated, next.conn.Outdated = false, true
					old.before = nil
					c.Pass(t.Context(), runners)
					if !old.Owns(liveID) || next.Owns(liveID) || runnergen.Open(path).Epoch(liveID) != 2 {
						t.Fatalf("rollback: source %v target %v epoch %d", old.Owns(liveID), next.Owns(liveID), c.Moves.Epoch(liveID))
					}
					checkWriter(t, c, old, next, 2)
				})
			}
		})
	}
}

func checkWriter(t *testing.T, c *runnergen.Coordinator, current, prior *driverRunner, epoch int64) {
	t.Helper()
	got, err := c.Writer(t.Context(), liveID, current)
	if err != nil || got != epoch {
		t.Fatalf("writer epoch %d: %v", got, err)
	}
	done, err := current.driver.Fences().Admit(liveID, &epoch)
	if err != nil {
		t.Fatal(err)
	}
	done()
	if _, err := c.Writer(t.Context(), liveID, prior); !errors.Is(err, runnergen.ErrMoving) {
		t.Fatal("host authorized the predecessor")
	}
	if _, err := prior.driver.Fences().Admit(liveID, &epoch); err == nil {
		t.Fatal("retired driver accepted the successor epoch")
	}
	stale := epoch - 1
	if _, err := prior.driver.Fences().Admit(liveID, &stale); err == nil {
		t.Fatal("predecessor accepted a delayed mutation")
	}
}

func TestInterruptedRollbackKeepsSharedStateAndRequiresPositiveExit(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"before-seal", "changed-source", "after-commit", "after-release"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			cfg := codex.Config{State: filepath.Join(dir, "state")}
			path := filepath.Join(dir, "epochs")
			old := &driverRunner{driver: codex.NewRuntime(cfg), conn: runnergen.Conn{Kind: "codex", Serial: 4, Born: time.Unix(1, 0), Outdated: true}}
			next := &driverRunner{driver: codex.NewRuntime(cfg), conn: runnergen.Conn{Kind: "codex", Serial: 1, Born: time.Unix(2, 0)}}
			raw, _ := json.Marshal(map[string]any{"session_id": liveID, "thread": "thread", "updated_at": time.Now()})
			if err := old.driver.Adopt(liveID, raw); err != nil {
				t.Fatal(err)
			}
			if phase == "before-seal" || phase == "changed-source" {
				old.drop = "runtime.seal"
			}
			if phase == "after-commit" {
				next.drop = "runtime.adopt"
			}
			runners := []runnergen.Runner{old, next}
			c := &runnergen.Coordinator{Moves: runnergen.Open(path)}
			c.Pass(t.Context(), runners)
			c = &runnergen.Coordinator{Moves: runnergen.Open(path), SourceGone: func(_ string, reg int64) bool { return reg == next.conn.Born.UnixNano() }}
			old.conn.Outdated, next.conn.Outdated = false, true
			old.drop, next.drop = "", ""
			if phase == "changed-source" {
				update, _ := json.Marshal(map[string]any{"session_id": liveID, "thread": "thread", "title": "late rename", "updated_at": time.Now()})
				if err := old.driver.Adopt(liveID, update); err != nil {
					t.Fatal(err)
				}
				c.Pass(t.Context(), []runnergen.Runner{old})
				if c.Moves.Moving(liveID) || !old.Owns(liveID) || c.Moves.Epoch(liveID) != 0 {
					t.Fatal("stale preparation stranded a changed source")
				}
				return
			}
			if phase == "after-commit" {
				c.Pass(t.Context(), runners)
				if held, _ := codex.NewRuntime(cfg).Held(); held != 1 {
					t.Fatal("rollback lost the durable conversation")
				}
				c.Pass(t.Context(), runners)
				checkWriter(t, c, old, next, 2)
				return
			}
			c.Pass(t.Context(), []runnergen.Runner{old})
			epoch, err := c.Writer(t.Context(), liveID, old)
			if err != nil || !old.Owns(liveID) || epoch == 0 {
				t.Fatalf("source not restored at a fresh epoch: %d %v", epoch, err)
			}
			done, err := old.driver.Fences().Admit(liveID, &epoch)
			if err != nil {
				t.Fatal(err)
			}
			done()
		})
	}
}
