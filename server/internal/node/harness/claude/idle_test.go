package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestClaudeIdleRetiresAndResumesAfterTheOldWorkerExits(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	synctest.Test(t, func(t *testing.T) {
		processes := make(chan *childFake, 4)
		r := NewRuntime(Config{State: state, Clock: fakeClock{}, Spawner: spawnFake{started: processes},
			Launchers: func(string, string) []LauncherSpec { return []LauncherSpec{{Name: "fixture", Binary: "claude"}} }})
		c := r.newConnection(t.Context())
		s := r.newSession(launch{ID: sid, ResumeID: sid, Launcher: "fixture", Cwd: "/fixture"})
		r.sessions[sid] = s
		if err := c.open(s); err != nil {
			t.Fatal(err)
		}
		old := <-processes
		t.Cleanup(old.Stop)
		old.emit(t, `{"type":"result","subtype":"success","result":"Export ready"}`)
		synctest.Wait()
		items := len(s.items[""])
		w, updated := s.worker, s.row.UpdatedAt
		now := r.cfg.Clock.Now()
		c.reapIdle(now.Add(time.Hour), 0)
		c.reapIdle(now.Add(time.Minute-time.Nanosecond), time.Minute)
		if s.worker != w {
			t.Fatal("worker retired before the idle deadline or while disabled")
		}

		stopped := make(chan struct{})
		go func() {
			c.reapIdle(now.Add(time.Minute), time.Minute)
			close(stopped)
		}()
		synctest.Wait()
		if row := s.snapshot(); row.Status != proto.StatusOffline || row.Capabilities.StopCause != proto.StopIdle ||
			row.TurnError != "" || row.UpdatedAt != updated {
			t.Fatalf("idle row = %+v", row)
		}
		restarted := NewRuntime(Config{State: state, Clock: fakeClock{}})
		if restored := restarted.sessions[sid]; restored == nil || restored.row.Capabilities.StopCause != proto.StopIdle ||
			restored.row.UpdatedAt != updated || restored.row.TurnError != "" {
			t.Fatalf("restored idle session = %+v", restored)
		}

		old.emit(t, `{"type":"assistant","message":{"id":"late","content":[{"type":"text","text":"late output"}]}}`)
		synctest.Wait()
		if s.row.Status != proto.StatusOffline || len(s.items[""]) != items {
			t.Fatal("late output changed the retired session")
		}
		if s.op.TryLock() {
			s.op.Unlock()
			t.Fatal("a send could resume before the old worker exited")
		}

		raw, _ := json.Marshal(params{ID: sid, Text: "Continue the export", ClientMsgID: "next"})
		sent := make(chan error, 1)
		sendStarted := make(chan struct{})
		go func() {
			close(sendStarted)
			_, err := c.request(t.Context(), "session.send", raw)
			sent <- err
		}()
		<-sendStarted
		if len(processes) != 0 {
			t.Fatal("a second worker started before the old one exited")
		}
		_ = old.stdout.Close()
		<-stopped
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		next := <-processes
		t.Cleanup(next.Stop)
		if !strings.Contains(strings.Join(next.spec.Args, " "), "--resume "+sid) ||
			!strings.Contains(string(<-next.received), "Continue the export") {
			t.Fatal("the next input did not use the same native session")
		}
		if _, err := c.request(t.Context(), "session.send", raw); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(processes) != 0 || len(next.received) != 0 {
			t.Fatal("retry delivered the message a second time")
		}
	})
}

func TestClaudeQuietExitKeepsOnlyConfirmedCompletion(t *testing.T) {
	t.Parallel()
	const success = `{"type":"result","subtype":"success","result":"Export ready"}`
	for _, tc := range []struct {
		name, result, closeMode string
		waitErr                 error
		cause                   proto.StopCause
		wantError               bool
	}{
		{name: "completed", result: success, cause: proto.StopIdle},
		{name: "failed process", result: success, waitErr: errors.New("exit status 1")},
		{name: "failed turn", result: `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Export failed"}`, wantError: true},
		{name: "interrupted turn", result: `{"type":"result","subtype":"success","result":"[ede_diagnostic] result_type=user last_content_type=n/a stop_reason=tool_use"}`},
		{name: "empty session"},
		{name: "quiet retirement", result: success, closeMode: "idle", cause: proto.StopIdle},
		{name: "resume without input", result: success, closeMode: "reopen", cause: proto.StopIdle},
		{name: "close after retirement", result: success, closeMode: "retired"},
		{name: "explicit close", result: success, closeMode: "explicit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				state := filepath.Join(t.TempDir(), "claude.json")
				processes := make(chan *childFake, 1)
				r := NewRuntime(Config{State: state, Clock: fakeClock{}, Spawner: spawnFake{started: processes, waitErr: tc.waitErr}})
				c := r.newConnection(t.Context())
				s := r.newSession(launch{ID: sid, ResumeID: sid, Cwd: "/fixture"})
				r.sessions[sid] = s
				if err := c.open(s); err != nil {
					t.Fatal(err)
				}
				p := <-processes
				t.Cleanup(p.Stop)
				if tc.result != "" {
					p.emit(t, tc.result)
				}
				if tc.closeMode == "" {
					_ = p.stdout.Close()
				} else {
					synctest.Wait()
					raw, _ := json.Marshal(params{ID: sid, OnlyIdle: tc.closeMode != "explicit"})
					if _, err := c.request(t.Context(), "session.close", raw); err != nil {
						t.Fatal(err)
					}
					if tc.closeMode == "retired" {
						raw, _ := json.Marshal(params{ID: sid})
						if _, err := c.request(t.Context(), "session.close", raw); err != nil {
							t.Fatal(err)
						}
					}
					if tc.closeMode == "reopen" {
						if err := c.open(s); err != nil {
							t.Fatal(err)
						}
						if row := s.snapshot(); row.Status != proto.StatusIdle || row.Capabilities.StopCause != proto.StopUnknown {
							t.Fatalf("reopened worker = %q (%q)", row.Status, row.Capabilities.StopCause)
						}
						next := <-processes
						t.Cleanup(next.Stop)
						_ = next.stdout.Close()
					}
				}
				synctest.Wait()
				restored := NewRuntime(Config{State: state, Clock: fakeClock{}}).sessions[sid]
				if restored == nil {
					t.Fatal("the last foreground observation was not persisted")
				}
				for _, row := range []proto.Session{s.snapshot(), restored.snapshot()} {
					if row.Status != proto.StatusOffline || row.Capabilities.StopCause != tc.cause {
						t.Fatalf("exit = %s (%q), want offline (%q)", row.Status, row.Capabilities.StopCause, tc.cause)
					}
					if (row.TurnError != "") != tc.wantError {
						t.Fatalf("exit turn error = %q", row.TurnError)
					}
				}
			})
		})
	}
}

func TestClaudeIdleProtectsOutstandingWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*Runtime, *session, time.Time)
	}{
		{"turn", func(_ *Runtime, s *session, _ time.Time) { s.turn = "turn" }},
		{"queued", func(_ *Runtime, s *session, _ time.Time) { s.order = []string{"queued"} }},
		{"question", func(_ *Runtime, s *session, _ time.Time) {
			s.worker.cards = map[string]context.CancelFunc{"question": func() {}}
		}},
		{"background", func(_ *Runtime, s *session, _ time.Time) { s.row.Background = []proto.BackgroundTask{{ID: "test"}} }},
		{"subagent", func(_ *Runtime, s *session, _ time.Time) { s.row.Subagents = []proto.Subagent{{Running: true}} }},
		{"compaction", func(_ *Runtime, s *session, _ time.Time) {
			s.row.Compaction = &proto.Compaction{State: proto.CompactionRunning}
		}},
		{"interrupt", func(_ *Runtime, s *session, _ time.Time) { s.interruption = &interruptFlight{} }},
		{"uncertain", func(_ *Runtime, s *session, now time.Time) {
			s.sent["input"] = &input{uncertain: errUncertain, uncertainAt: now}
		}},
		{"operation", func(_ *Runtime, s *session, _ time.Time) {
			s.op.Lock()
		}},
		{"new", func(_ *Runtime, s *session, _ time.Time) { s.native = false }},
		{"fork", func(_ *Runtime, s *session, _ time.Time) { s.launch.Fork = true }},
		{"draining", func(r *Runtime, _ *session, _ time.Time) { r.Drain(true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := NewRuntime(Config{Clock: fakeClock{}})
			now := r.cfg.Clock.Now()
			s := r.newSession(launch{ID: sid, ResumeID: sid})
			s.worker = &worker{}
			s.worker.used.Touch(now)
			tc.change(r, s, now.Add(time.Minute))
			c := r.newConnection(t.Context())
			if retired, _ := c.takeIdle(s, now.Add(time.Minute), time.Minute); retired != nil {
				s.op.Unlock()
				t.Fatal("busy worker was detached")
			}
		})
	}
}

type idleTestClock struct{ unix atomic.Int64 }

func (c *idleTestClock) Now() time.Time  { return time.Unix(c.unix.Load(), 0).UTC() }
func (c *idleTestClock) Set(t time.Time) { c.unix.Store(t.Unix()) }

// Use the native assistant tool_use and user tool_result envelopes from
// the transcript and stream-json fixtures, with synthetic IDs and content.
func TestClaudeIdleUsesLiveTimerReceipts(t *testing.T) {
	t.Parallel()
	const ttl = 20 * time.Minute
	const success = `{"type":"result","subtype":"success","is_error":false}`
	timer := func(id, name, input, replyType, receipt string, failed bool) []string {
		return []string{
			fmt.Sprintf(`{"type":"assistant","uuid":%q,"parent_tool_use_id":null,"message":{"id":%q,"role":"assistant","content":[{"type":"tool_use","id":%q,"name":%q,"input":%s}]}}`,
				"msg-"+id, "msg-"+id, id, name, input),
			fmt.Sprintf(`{"type":%q,"uuid":%q,"parent_tool_use_id":null,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":%q,"is_error":%t}]}}`,
				replyType, "receipt-"+id, id, receipt, failed),
			success,
		}
	}
	wakeup := timer("w1", "ScheduleWakeup", `{"delaySeconds":1800,"prompt":"Check the export"}`,
		"user", "Next wakeup scheduled for 12:30:00 (in 1800s).", false)
	for _, tc := range []struct {
		name   string
		first  []string
		cancel []string
		keepAt time.Duration
		reapAt time.Duration
	}{
		{name: "wakeup survives TTL and expires", first: wakeup, keepAt: 25 * time.Minute, reapAt: 31 * time.Minute},
		{name: "cancel before the scheduled wakeup", first: wakeup, cancel: timer("w2", "ScheduleWakeup", `{"stop":true}`, "user", "Wakeup stopped", false), reapAt: 21 * time.Minute},
		{name: "failed cancellation keeps the wakeup", first: wakeup, cancel: timer("w2", "ScheduleWakeup", `{"stop":true}`, "user", "Cancellation failed", true), keepAt: 25 * time.Minute, reapAt: 31 * time.Minute},
		{name: "cron keeps its worker", first: timer("c1", "CronCreate", `{"recurring":false}`, "user", "Scheduled job fixture-job", false), keepAt: 48 * time.Hour},
		{name: "failed cron creates no timer", first: timer("c1", "CronCreate", `{}`, "user", "Scheduling failed", true), reapAt: ttl},
		{name: "replayed result creates no timer", first: timer("c1", "CronCreate", `{}`, "user_message_replay", "Scheduled job fixture-job", false), reapAt: ttl},
		{name: "no timer", first: []string{success}, reapAt: ttl},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				processes := make(chan *childFake, 4)
				start := time.Unix(126, 0).UTC()
				clock := &idleTestClock{}
				clock.Set(start)
				r := NewRuntime(Config{Clock: clock, Spawner: spawnFake{started: processes},
					Launchers: func(string, string) []LauncherSpec { return []LauncherSpec{{Name: "fixture", Binary: "claude"}} }})
				c := r.newConnection(t.Context())
				s := r.newSession(launch{ID: sid, ResumeID: sid, Launcher: "fixture", Cwd: "/fixture"})
				r.sessions[sid] = s
				if err := c.open(s); err != nil {
					t.Fatal(err)
				}
				old := <-processes
				t.Cleanup(old.Stop)
				w := s.worker
				old.emit(t, tc.first...)
				synctest.Wait()
				if s.snapshot().Status != proto.StatusIdle || !s.quiet(clock.Now()) {
					t.Fatalf("native turn did not settle: %s", s.row.Status)
				}
				if len(tc.cancel) > 0 {
					clock.Set(start.Add(time.Minute))
					old.emit(t, tc.cancel...)
					synctest.Wait()
				}
				if tc.keepAt > 0 {
					clock.Set(start.Add(tc.keepAt))
					c.reapIdle(clock.Now(), ttl)
					if s.worker != w {
						t.Fatalf("worker retired with a timer pending at %v", tc.keepAt)
					}
				}
				if tc.reapAt == 0 {
					return
				}
				clock.Set(start.Add(tc.reapAt))
				retired := make(chan struct{})
				go func() {
					c.reapIdle(clock.Now(), ttl)
					close(retired)
				}()
				synctest.Wait()
				if s.worker != nil || s.row.Capabilities.StopCause != proto.StopIdle {
					t.Fatalf("no timer should protect the worker at %v", tc.reapAt)
				}
				_ = old.stdout.Close()
				<-retired

				raw, err := json.Marshal(params{ID: sid, Text: "Continue the export", ClientMsgID: "next"})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := c.request(t.Context(), "session.send", raw); err != nil {
					t.Fatal(err)
				}
				next := <-processes
				t.Cleanup(next.Stop)
				if !strings.Contains(strings.Join(next.spec.Args, " "), "--resume "+sid) ||
					!strings.Contains(string(<-next.received), "Continue the export") {
					t.Fatal("next input did not resume the same native session")
				}
				if _, err := c.request(t.Context(), "session.send", raw); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if len(processes) != 0 || len(next.received) != 0 {
					t.Fatal("retry delivered the input a second time")
				}
			})
		})
	}
}

// A session whose process went has nothing at work, however it went: closed with its task, ended by itself, or stopped
// because it did not answer. One that kept a background command, a sub-agent or a compaction on its row counted as busy
// for good: it never left an older runner, and a node without runners waited for it for days and took no update.
func TestASessionWithoutItsProcessHasNoWorkLeft(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *connection, *session, *childFake){
		"closed": func(t *testing.T, c *connection, _ *session, _ *childFake) {
			if _, err := c.request(t.Context(), "session.close", json.RawMessage(`{"session_id":"`+sid+`"}`)); err != nil {
				t.Fatal(err)
			}
		},
		"exited":  func(_ *testing.T, _ *connection, _ *session, p *childFake) { p.Stop() },
		"stopped": func(_ *testing.T, c *connection, s *session, _ *childFake) { c.endWorker(s) },
		"unsettled interrupt": func(t *testing.T, c *connection, s *session, _ *childFake) {
			s.mu.Lock()
			s.turn = "t1"
			s.row.Status = proto.StatusWorking
			s.mu.Unlock()
			if _, err := c.interrupt(t.Context(), s, false); err != nil {
				t.Fatal(err)
			}
			// Worker ignores the interrupt control request, so finishInterrupt times out and stops it.
			time.Sleep(c.cfg.ControlTimeout + time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				processes := make(chan *childFake, 1)
				r := NewRuntime(Config{Clock: fakeClock{}, Spawner: spawnFake{started: processes},
					Launchers: func(string, string) []LauncherSpec { return []LauncherSpec{{Name: "fixture", Binary: "claude"}} }})
				c := r.newConnection(t.Context())
				s := r.newSession(launch{ID: sid, ResumeID: sid, Launcher: "fixture", Cwd: "/fixture"})
				r.sessions[sid] = s
				if err := c.open(s); err != nil {
					t.Fatal(err)
				}
				p := <-processes
				t.Cleanup(p.Stop)
				p.emit(t, `{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"call-1","task_type":"local_bash","description":"Watch the export"}`,
					`{"type":"system","subtype":"task_started","task_id":"a1","tool_use_id":"call-2","task_type":"local_agent","description":"Check the totals"}`,
					`{"type":"system","subtype":"status","status":"compacting"}`)
				synctest.Wait()
				if row := s.snapshot(); len(row.Background) != 1 || len(row.Subagents) != 1 || !row.Subagents[0].Running || row.Compaction == nil || s.quiet(time.Now()) {
					t.Fatalf("before: %+v", row)
				}
				end(t, c, s, p)
				synctest.Wait()
				row := s.snapshot()
				if row.AtWork() || row.BackgroundWorking || row.Compaction != nil || !s.quiet(time.Now()) {
					t.Fatalf("still at work without a process: %+v", row)
				}
				if done := row.BackgroundEnded(); len(done) != 1 || done[0].Status != proto.TaskStatusCancelled || done[0].EndedAt == nil {
					t.Fatalf("the background command's end is not told: %+v", done)
				}
				if a := row.Subagents[0]; a.Running || a.Status != proto.SubagentStatusCancelled {
					t.Fatalf("the sub-agent: %+v", a)
				}
			})
		})
	}
}
