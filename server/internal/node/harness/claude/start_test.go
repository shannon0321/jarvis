package claude

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// launcherFake accepts writes and exits before the first frame until the configured
// failures run out. Later launches answer the driver's requests.
type launcherFake struct {
	mu       sync.Mutex
	ends     int
	lifetime time.Duration // time before a failed launch exits, one second by default
	prints   []string      // on stderr and stdout, by a launch that ends
	dies     string        // a frame that the CLI gives as it is asked anything, before it ends
	prelude  string        // a frame emitted before stalling when silent is true
	silent   bool          // the launcher neither ends nor runs a CLI
	launches int
	given    []string // every line that any process was given
	last     *launchedFake
}

type launchedFake struct {
	in   *io.PipeReader
	inW  *io.PipeWriter
	out  *io.PipeReader
	outW *io.PipeWriter
	exit error
}

func (p *launchedFake) Input() io.Writer  { return p.inW }
func (p *launchedFake) Output() io.Reader { return p.out }
func (p *launchedFake) Wait() error       { return p.exit }
func (p *launchedFake) Stop()             { _, _ = p.in.Close(), p.outW.Close() }

func (l *launcherFake) Spawn(_ context.Context, spec LaunchSpec) (Process, error) {
	p := &launchedFake{}
	p.in, p.inW = io.Pipe()
	p.out, p.outW = io.Pipe()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.launches++
	l.last = p
	fails, prints, dies := l.launches <= l.ends, l.prints, l.dies
	if fails || dies != "" {
		p.exit = errors.New("exit status 1")
	}
	if fails {
		time.AfterFunc(cmp.Or(l.lifetime, time.Second), func() {
			for _, line := range prints {
				_, _ = fmt.Fprintln(spec.Stderr, line)
				_, _ = fmt.Fprintln(p.outW, line)
			}
			p.Stop()
		})
	}
	go func() {
		defer p.Stop()
		lines := bufio.NewScanner(p.in)
		for lines.Scan() {
			l.mu.Lock()
			l.given = append(l.given, lines.Text())
			silent, prelude := l.silent, l.prelude
			l.mu.Unlock()
			if fails {
				continue
			}
			if dies != "" {
				_, _ = fmt.Fprintln(p.outW, dies)
				return
			}
			if silent && prelude != "" {
				_, _ = fmt.Fprintln(p.outW, prelude)
				continue
			}
			var request struct {
				ID string `json:"request_id"`
			}
			if json.Unmarshal(lines.Bytes(), &request) == nil && request.ID != "" && !silent {
				_, _ = fmt.Fprintf(p.outW, `{"type":"control_response","response":{"subtype":"success","request_id":%q}}`+"\n", request.ID)
			}
		}
	}()
	return p, nil
}

// failing makes the next n launches fail, and says how many there were before.
func (l *launcherFake) failing(n int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ends = l.launches + n
	return l.launches
}

// dying has the CLI give frame and end, as soon as it is asked anything.
func (l *launcherFake) dying(frame string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dies = frame
}

// told is how many of the lines that any process was given hold text, and how many processes there were.
func (l *launcherFake) told(text string) (lines, launches int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.given {
		if strings.Contains(line, text) {
			lines++
		}
	}
	return lines, l.launches
}

// emit has the CLI that runs give frames.
func (l *launcherFake) emit(t *testing.T, frames ...string) {
	t.Helper()
	l.mu.Lock()
	p := l.last
	l.mu.Unlock()
	for _, frame := range frames {
		if _, err := fmt.Fprintln(p.outW, frame); err != nil {
			t.Fatal(err)
		}
	}
	synctest.Wait()
}

// stop ends the process that runs.
func (l *launcherFake) stop() {
	l.mu.Lock()
	p := l.last
	l.mu.Unlock()
	p.Stop()
	synctest.Wait()
}

// launchFixture is a driver on launcher, and all that it tells: its log and its events.
type launchFixture struct {
	*launcherFake
	peer *rpc.Peer
	mu   *sync.Mutex
	said *strings.Builder
	rows map[string]proto.Session
	busy func() bool
}

func launchedBy(t *testing.T, launcher *launcherFake, configure ...func(*Config)) launchFixture {
	t.Helper()
	f := launchFixture{launcherFake: launcher, mu: &sync.Mutex{}, said: &strings.Builder{}, rows: map[string]proto.Session{}}
	server, host := net.Pipe()
	t.Cleanup(func() { _, _ = server.Close(), host.Close() })
	f.peer = rpc.New("fixture", host)
	f.peer.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return map[string]bool{}, nil }
	f.peer.OnEvent = func(kind string, raw json.RawMessage) {
		f.mu.Lock()
		defer f.mu.Unlock()
		fmt.Fprintf(f.said, "event %s %s\n", kind, raw)
		var listed struct{ Sessions []proto.Session }
		if kind == "runtime.sessions" && json.Unmarshal(raw, &listed) == nil {
			clear(f.rows)
			for _, row := range listed.Sessions {
				f.rows[row.SessionID] = row
			}
		}
	}
	cfg := Config{Spawner: launcher, ControlTimeout: time.Second,
		Launchers: func(string, string) []LauncherSpec { return []LauncherSpec{{Name: "wrapped", Binary: "launcher"}} },
		Logf: func(format string, args ...any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			fmt.Fprintf(f.said, "log "+format+"\n", args...)
		},
		OnUnhandledEvent: func(e UnhandledEvent) {
			f.mu.Lock()
			defer f.mu.Unlock()
			fmt.Fprintf(f.said, "unhandled %+v\n", e)
		}}
	for _, edit := range configure {
		edit(&cfg)
	}
	r := NewRuntime(cfg)
	f.busy = r.Busy
	go func() { _ = f.peer.Serve(t.Context(), host) }()
	go func() { _ = r.Serve(t.Context(), server) }()
	synctest.Wait()
	return f
}

func (f launchFixture) row() (proto.Session, bool) {
	synctest.Wait()
	time.Sleep(time.Second) // the push of a change waits for the others of its moment
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[sid]
	return row, ok
}

func (f launchFixture) items(t *testing.T) []proto.Item {
	t.Helper()
	var pg page
	if err := f.peer.Call(t.Context(), "session.items", map[string]string{"session_id": sid}, &pg); err != nil {
		t.Fatal(err)
	}
	return pg.Items
}

const launchPrompt = "Check the example build"

type launchInput struct {
	name, method string
	asleep       bool // the session ran before
	params       map[string]string
}

// launchInputs are the calls that bring a message to a session whose process has to be started first.
var launchInputs = []launchInput{
	{"a new session", "session.start", false, map[string]string{"session_id": sid, "cwd": "/fixture", "prompt": launchPrompt, "client_msg_id": "m1"}},
	{"a message that wakes a session", "session.send", true, map[string]string{"session_id": sid, "text": launchPrompt, "client_msg_id": "m1"}},
	{"a resume with a message", "session.resume", true, map[string]string{"resume_session_id": sid, "prompt": launchPrompt, "client_msg_id": "m1"}},
}

// asleep runs a first turn, and leaves the session without a process.
func (f launchFixture) asleep(t *testing.T) {
	t.Helper()
	if err := f.peer.Call(t.Context(), "session.start", map[string]string{"session_id": sid, "cwd": "/fixture", "prompt": "Begin"}, nil); err != nil {
		t.Fatalf("session.start: %v", err)
	}
	f.emit(t, `{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000001","message":{"content":[{"type":"text","text":"Ready"}]}}`,
		`{"type":"result","subtype":"success","result":"Ready"}`)
	if err := f.peer.Call(t.Context(), "session.close", map[string]string{"session_id": sid}, nil); err != nil {
		t.Fatalf("session.close: %v", err)
	}
	if row, _ := f.row(); row.Status != proto.StatusOffline || row.TurnError != "" {
		t.Fatalf("the session is not asleep: %+v", row)
	}
}

func TestAFailedLaunchIsMadeAgainAndTheMessageGoesInOnce(t *testing.T) {
	for _, input := range launchInputs {
		t.Run(input.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := launchedBy(t, &launcherFake{})
				if input.asleep {
					f.asleep(t)
				}
				before := f.failing(2)
				err := f.peer.Call(t.Context(), input.method, input.params, nil)
				time.Sleep(time.Minute)
				row, _ := f.row()
				lines, launches := f.told(launchPrompt)
				if err != nil || lines != 1 || launches-before != 3 {
					t.Fatalf("%s answered %v; the message went in %d times over %d launches, want once over 3; the row has status %q, turn error %q",
						input.method, err, lines, launches-before, row.Status, row.TurnErrorCode)
				}
				if row.Status != proto.StatusWorking || row.TurnError != "" {
					t.Fatalf("row = status %q, turn error %q", row.Status, row.TurnError)
				}
				if sent := messages(f.items(t), "m1"); sent != 1 {
					t.Fatalf("the conversation shows the message %d times", sent)
				}
			})
		})
	}
}

func messages(items []proto.Item, client string) (n int) {
	for _, item := range items {
		if item.ClientMsgID == client {
			n++
		}
	}
	return n
}

func TestSlowLauncherExitReportsItsFailureOnTheFirstAttempt(t *testing.T) {
	for _, method := range []string{"launchers.models", "session.start"} {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const duration = 25 * time.Second
				f := launchedBy(t, &launcherFake{ends: 4, lifetime: duration, prints: []string{"proxy connection failed for private.example"}})
				params := map[string]string{"launcher": "wrapped"}
				if method == "session.start" {
					params = launchInputs[0].params
				}
				began := time.Now()
				err := f.peer.Call(t.Context(), method, params, nil)
				lines, launches := f.told(launchPrompt)
				refused := rpc.ErrorFrom(err)
				var data struct{ Delivered, Launcher, Detail string }
				if refused == nil || refused.Code != proto.CodeLaunchFailed || json.Unmarshal(refused.Data, &data) != nil ||
					data.Delivered != "none" || data.Launcher != "wrapped" || data.Detail != "exit status 1 after 25s: network check failed" ||
					strings.Contains(refused.Message, "private.example") || lines != 0 || launches != 1 || time.Since(began) != duration {
					t.Fatalf("%s: %v (%+v), %d launches in %s, sent %d times", method, err, data, launches, time.Since(began), lines)
				}
			})
		})
	}
}

func TestALauncherThatNeverComesUpFailsTheStartWithNothingDelivered(t *testing.T) {
	for _, input := range launchInputs {
		t.Run(input.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := launchedBy(t, &launcherFake{})
				if input.asleep {
					f.asleep(t)
				}
				before, begun := f.failing(100), time.Now()
				err := f.peer.Call(t.Context(), input.method, input.params, nil)
				took := time.Since(begun)
				row, listed := f.row()
				lines, launches := f.told(launchPrompt)
				var refused *rpc.Error
				var data struct{ Delivered string }
				if !errors.As(err, &refused) || refused.Code != "launch_failed" || json.Unmarshal(refused.Data, &data) != nil || data.Delivered != "none" {
					t.Fatalf("%s ended with %#v after %d launches, want launch_failed with nothing delivered; the row has status %q, turn error %q",
						input.method, err, launches-before, row.Status, row.TurnErrorCode)
				}
				if lines != 0 || launches-before != 4 || took != 10*time.Second { // 4 launches of a second, 2 seconds apart
					t.Fatalf("the message went in %d times over %d launches in %s", lines, launches-before, took)
				}
				if listed != input.asleep || row.TurnError != "" || row.TurnErrorCode != "" || listed && row.Status != proto.StatusOffline {
					t.Fatalf("listed %t, row = %+v", listed, row)
				}
				if input.asleep && messages(f.items(t), "m1") != 0 {
					t.Fatal("the conversation shows the message as sent")
				}

				// Nothing was sent, so the same message goes in once the launcher works.
				f.failing(0)
				if err := f.peer.Call(t.Context(), input.method, input.params, nil); err != nil {
					t.Fatalf("again: %v", err)
				}
				if lines, _ := f.told(launchPrompt); lines != 1 {
					t.Fatalf("the message went in %d times once the launcher worked", lines)
				}
			})
		})
	}
}

// What a process did after its first frame is not known, so it is not started again for the same message.
func TestAnExitAfterTheFirstFrameIsNeverRepeated(t *testing.T) {
	t.Run("with the message", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := launchedBy(t, &launcherFake{})
			f.asleep(t)
			_, before := f.told("")
			if err := f.peer.Call(t.Context(), "session.send", map[string]string{"session_id": sid, "text": launchPrompt, "client_msg_id": "m1"}, nil); err != nil {
				t.Fatal(err)
			}
			f.emit(t, `{"type":"system","subtype":"init","model":"sonnet"}`)
			f.stop()
			time.Sleep(time.Minute)
			row, _ := f.row()
			lines, launches := f.told(launchPrompt)
			if lines != 1 || launches-before != 1 || row.Status != proto.StatusOffline || row.TurnErrorCode != "claude_process_exited" {
				t.Fatalf("the message went in %d times over %d launches; status %q, turn error %q", lines, launches-before, row.Status, row.TurnErrorCode)
			}
		})
	})
	t.Run("before the message", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := launchedBy(t, &launcherFake{})
			f.asleep(t)
			_, before := f.told("")
			f.dying(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["No conversation found"]}`)
			err := f.peer.Call(t.Context(), "session.send", map[string]string{"session_id": sid, "text": launchPrompt, "client_msg_id": "m1"}, nil)
			time.Sleep(time.Minute)
			lines, launches := f.told(launchPrompt)
			var refused *rpc.Error
			if !errors.As(err, &refused) || !strings.Contains(string(refused.Data), `"delivered":"none"`) || lines != 0 || launches-before != 1 {
				t.Fatalf("send = %#v; the message went in %d times over %d launches", err, lines, launches-before)
			}
		})
	})
}

// A launcher can print a credential, an address or what it was asked. None of it leaves the driver, on any launch.
func TestWhatAFailingLauncherPrintsReachesNobody(t *testing.T) {
	const token, address = "sk-example-0123456789abcdef", "private.example.com/internal"
	inputs := append(slices.Clone(launchInputs), launchInput{"a check of the launcher", "launchers.check", false,
		map[string]string{"launcher": "wrapped", "cwd": "/fixture", "prompt": launchPrompt}})
	for _, input := range inputs {
		t.Run(input.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := launchedBy(t, &launcherFake{prints: []string{
					"proxy connection failed for https://" + address + "?user=me",
					"Authorization: Bearer " + token,
					`{"error":"` + token + `","url":"https://` + address + `"}`,
					"{" + token,
					"request was: " + launchPrompt,
				}})
				if input.asleep {
					f.asleep(t)
				}
				f.failing(100)
				err := f.peer.Call(t.Context(), input.method, input.params, nil)
				refused := rpc.ErrorFrom(err)
				if refused == nil {
					t.Errorf("%s = %v, want a start error", input.method, err)
					refused = &rpc.Error{}
				}
				time.Sleep(time.Minute)
				row, _ := f.row()
				listed, _ := json.Marshal(row)
				f.mu.Lock()
				told := f.said.String() + refused.Error() + string(refused.Data) + string(listed)
				f.mu.Unlock()
				for _, secret := range []string{token, "private.example.com", launchPrompt} {
					if i := strings.Index(told, secret); i >= 0 {
						t.Errorf("%q left the driver: %s", secret, told[max(0, i-160):min(len(told), i+80)])
					}
				}
				if n := strings.Count(f.said.String(), "network check failed"); n == 0 || !strings.Contains(refused.Error(), "network check failed") {
					t.Errorf("the reason has no name: %d log lines, error %v", n, refused)
				}
			})
		})
	}
}

// A launcher that neither ends nor shows its CLI holds the session no longer than the handshake may take.
func TestALauncherThatShowsNoCLIIsEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := launchedBy(t, &launcherFake{silent: true})
		begun := time.Now()
		err := f.peer.Call(t.Context(), "session.start", launchInputs[0].params, nil)
		var refused *rpc.Error
		if !errors.As(err, &refused) || refused.Code != proto.CodeAgentStartStalled || !strings.Contains(string(refused.Data), `"delivered":"none"`) {
			t.Fatalf("start = %#v", err)
		}
		if lines, launches := f.told(launchPrompt); lines != 0 || launches != 1 || time.Since(begun) != 2*time.Minute {
			t.Fatalf("the message went in %d times over %d launches in %s", lines, launches, time.Since(begun))
		}
		synctest.Wait()
		if _, err := f.last.inW.Write([]byte("{}\n")); err == nil {
			t.Fatal("the launcher still runs")
		}
	})
}

// A session is listed as starting until its CLI answers, and its runner stays for it. An owner's Stop or Close ends the
// launch, and its message with it.
func TestASessionStartsUntilItsCLIAnswersOrItsOwnerStopsIt(t *testing.T) {
	for name, method := range map[string]string{"left alone": "", "interrupted": "session.interrupt", "closed": "session.close"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := launchedBy(t, &launcherFake{})
				f.failing(2)
				started := make(chan error, 1)
				go func() { started <- f.peer.Call(t.Context(), "session.start", launchInputs[0].params, nil) }()
				time.Sleep(time.Second)
				if row, listed := f.row(); !listed || !row.Starting || !f.busy() {
					t.Fatalf("before its CLI answered: listed %t, starting %t, busy %t", listed, row.Starting, f.busy())
				}
				if method != "" {
					begun := time.Now()
					stopped := f.peer.Call(t.Context(), method, map[string]string{"session_id": sid}, nil)
					if err := <-started; stopped != nil || err == nil || time.Since(begun) > time.Second {
						t.Fatalf("%s: %v; the start ended with %v, %s later", method, stopped, err, time.Since(begun))
					}
					time.Sleep(time.Minute)
				} else if err := <-started; err != nil {
					t.Fatal(err)
				}
				lines, launches := f.told(launchPrompt)
				if row, listed := f.row(); listed != (method == "") || row.Starting || lines != map[bool]int{true: 1}[listed] || !listed && launches > 2 {
					t.Fatalf("listed %t, starting %t; the message went in %d times over %d launches", listed, row.Starting, lines, launches)
				}
			})
		})
	}
}

// A turn that a gateway refused over one asset goes on in a clean process. Its launcher can fail like any other.
func TestACleanRetryStartsAFailedLauncherAgain(t *testing.T) {
	root := t.TempDir()
	policy := `{"wrapped":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["policy_conflict"],"entity_patterns":["entity=([^ ]+)"]}}}`
	if err := os.WriteFile(filepath.Join(root, "launcher-environment.json"), []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		f := launchedBy(t, &launcherFake{}, func(cfg *Config) {
			cfg.State = filepath.Join(root, "companions", "claude.json")
			cfg.Launchers = func(string, string) []LauncherSpec {
				return []LauncherSpec{{Name: "wrapped", Binary: "launcher", Model: "example", CatalogOnly: true, Catalog: []proto.ProviderModel{{ID: "example"}}}}
			}
		})
		if err := f.peer.Call(t.Context(), "session.start", map[string]string{"session_id": sid, "cwd": "/fixture", "prompt": "inspect https://example.com/asset"}, nil); err != nil {
			t.Fatal(err)
		}
		before := f.failing(2)
		f.emit(t, `{"type":"result","is_error":true,"result":"policy_conflict entity=https://example.com/asset"}`)
		time.Sleep(time.Minute)
		row, _ := f.row()
		lines, launches := f.told(`"type":"user"`)
		if lines != 2 || launches-before != 3 || row.Status != proto.StatusWorking || row.TurnError != "" {
			t.Fatalf("%d messages went in, over %d launches for the retry; status %q, turn error %q", lines, launches-before, row.Status, row.TurnError)
		}
	})
}

// A resume on another launcher that never comes up leaves the session on the one it had, on the disk too.
func TestAFailedResumeKeepsTheLauncherItHad(t *testing.T) {
	state := filepath.Join(t.TempDir(), "claude.json")
	synctest.Test(t, func(t *testing.T) {
		f := launchedBy(t, &launcherFake{}, func(cfg *Config) {
			cfg.State = state
			cfg.Launchers = func(string, string) []LauncherSpec {
				return []LauncherSpec{{Name: "wrapped", Binary: "launcher"}, {Name: "other", Binary: "launcher"}}
			}
		})
		f.asleep(t)
		f.failing(100)
		if err := f.peer.Call(t.Context(), "session.resume", map[string]string{"resume_session_id": sid, "launcher": "other", "prompt": launchPrompt}, nil); err == nil {
			t.Fatal("the resume did not fail")
		}
		row, _ := f.row()
		var kept []stored
		if raw, err := os.ReadFile(state); err != nil || json.Unmarshal(raw, &kept) != nil || len(kept) != 1 {
			t.Fatalf("kept %s, %v", raw, err)
		}
		if row.Launcher != "wrapped" || kept[0].Launcher != "wrapped" {
			t.Fatalf("the session is on %q, and kept on %q", row.Launcher, kept[0].Launcher)
		}
	})
}

// Stopping a cold Claude send while its launcher is silent during the handshake terminates the unheard process instead of
// leaving it attached to the session.
func TestStopDuringClaudeHandshakeStopsUnheardProcess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := launchedBy(t, &launcherFake{})
		f.asleep(t)
		f.launcherFake.mu.Lock()
		f.silent = true
		f.launcherFake.mu.Unlock()
		sendErr := make(chan error, 1)
		go func() {
			sendErr <- f.peer.Call(t.Context(), "session.send", map[string]string{"session_id": sid, "text": launchPrompt}, nil)
		}()
		synctest.Wait()
		f.launcherFake.mu.Lock()
		proc := f.last
		f.launcherFake.mu.Unlock()
		if err := f.peer.Call(t.Context(), "session.stop", map[string]string{"session_id": sid}, nil); err != nil {
			t.Fatalf("session.stop: %v", err)
		}
		if err := <-sendErr; err == nil {
			t.Fatal("stopped cold send succeeded instead of aborting")
		}
		if lines, _ := f.told(launchPrompt); lines != 0 {
			t.Fatalf("stopped message was written %d times, want 0", lines)
		}
		if _, err := proc.inW.Write([]byte("probe\n")); err == nil {
			t.Fatal("stopped handshake left its unheard process running")
		}
		if row, ok := f.row(); !ok || row.Status != proto.StatusOffline {
			t.Fatalf("stopped handshake left session listed=%t status=%q, want offline", ok, row.Status)
		}
	})
}

// Stopping a cold Claude send after the CLI emits its first frame but before it answers initialize still stops and reaps
// that worker, so an immediate follow-up send starts a clean process instead of writing to the dying one.
func TestStopAfterFirstFrameBeforeHandshakeReapsWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := launchedBy(t, &launcherFake{})
		f.asleep(t)
		f.launcherFake.mu.Lock()
		f.silent = true
		f.prelude = `{"type":"system","subtype":"init","session_id":"` + sid + `"}`
		f.launcherFake.mu.Unlock()
		sendErr := make(chan error, 1)
		go func() {
			sendErr <- f.peer.Call(t.Context(), "session.send", map[string]string{"session_id": sid, "text": launchPrompt}, nil)
		}()
		synctest.Wait()
		f.launcherFake.mu.Lock()
		first := f.last
		f.launcherFake.mu.Unlock()
		if err := f.peer.Call(t.Context(), "session.stop", map[string]string{"session_id": sid}, nil); err != nil {
			t.Fatalf("session.stop: %v", err)
		}
		if err := <-sendErr; err == nil {
			t.Fatal("stopped cold send succeeded instead of aborting")
		}
		if _, err := first.inW.Write([]byte("probe\n")); err == nil {
			t.Fatal("stopped handshake left the heard-but-uninitialized process running")
		}
		f.launcherFake.mu.Lock()
		f.silent, f.prelude = false, ""
		f.launcherFake.mu.Unlock()
		if err := f.peer.Call(t.Context(), "session.send", map[string]string{"session_id": sid, "text": "Second try"}, nil); err != nil {
			t.Fatalf("follow-up send after stopped handshake failed: %v", err)
		}
		if lines, _ := f.told("Second try"); lines != 1 {
			t.Fatalf("follow-up message was written %d times, want 1", lines)
		}
	})
}
