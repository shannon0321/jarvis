package assistant

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// transcriptChat is a conversation's transcript file in one of the two formats the nodes read, paged by the real
// transcript.File.PageTurns (so also by the real injected-prompt recognition) instead of the fake hub's own paging.
// The run key tests (schedule_state_set, the watcher's commit) look for the latest scheduled prompt in the last
// schedule.TaskStateTurns turns of that page, which start at prompts the node counts as a user's: a scheduled prompt is not
// one, so the page reaches back past it (#8874, #8935).
type transcriptChat struct {
	t     *testing.T
	codex bool
	file  *transcript.File
	path  string
	mu    sync.Mutex
	n     int
}

func newTranscriptChat(t *testing.T, codex bool) *transcriptChat {
	t.Helper()
	c := &transcriptChat{t: t, codex: codex, path: filepath.Join(t.TempDir(), "chat.jsonl")}
	c.file = transcript.NewFile(c.path)
	if codex {
		c.write(`{"timestamp":"2026-10-28T08:42:16.027Z","ordinal":0,"type":"session_meta","payload":{"session_id":"01a1","id":"01a1","cwd":"/r/fake","originator":"codex-tui","cli_version":"0.210.1"}}`)
	}
	return c
}

func (c *transcriptChat) write(line string) {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := os.OpenFile(c.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		c.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.file.Refresh(); err != nil {
		c.t.Fatal(err)
	}
}

func (c *transcriptChat) id(prefix string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return fmt.Sprintf("%s%d", prefix, c.n)
}

func quoteJSON(text string) string {
	b, _ := json.Marshal(text)
	return string(b)
}

// user is a message that opens a turn: the scheduled run's prompt (an injected one) or the user's own.
func (c *transcriptChat) user(text string) {
	c.t.Helper()
	id := c.id("u")
	if c.codex {
		c.write(fmt.Sprintf(`{"timestamp":"2026-10-28T08:42:48.954Z","ordinal":%s,"type":"history_mutation","payload":{"display_completions":[{"turn_id":"t","item":{"type":"UserMessage","id":%q,"content":[{"type":"text","text":%s,"text_elements":[]}]}}],"version":1,"operation":"append","items":[]}}`, id[1:], id, quoteJSON(text)))
		return
	}
	c.write(fmt.Sprintf(`{"type":"user","uuid":%q,"message":{"role":"user","content":%s}}`, id, quoteJSON(text)))
}

func (c *transcriptChat) assistant(text string) {
	c.t.Helper()
	id := c.id("a")
	if c.codex {
		c.write(fmt.Sprintf(`{"timestamp":"2026-10-28T08:43:50.000Z","ordinal":%s,"type":"history_mutation","payload":{"display_completions":[{"turn_id":"t","item":{"type":"AgentMessage","id":%q,"content":[{"type":"Text","text":%s}],"phase":"final_answer"}}]}}`, id[1:], id, quoteJSON(text)))
		return
	}
	c.write(fmt.Sprintf(`{"type":"assistant","uuid":%q,"message":{"role":"assistant","content":[{"type":"text","text":%s}]}}`, id, quoteJSON(text)))
}

// toolCall is a tool call and its result (Claude's transcript carries the result as a user line).
func (c *transcriptChat) toolCall(result string) {
	c.t.Helper()
	call, line := c.id("tu"), c.id("r")
	c.write(fmt.Sprintf(`{"type":"assistant","uuid":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":"ls"}}]}}`, c.id("a"), call))
	c.write(fmt.Sprintf(`{"type":"user","uuid":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":%s}]}}`, line, call, quoteJSON(result)))
}

// queued is a message the user sent while the agent worked (Claude's queued_command; Codex does not log one).
func (c *transcriptChat) queued(text string) {
	c.t.Helper()
	c.write(fmt.Sprintf(`{"type":"attachment","uuid":%q,"attachment":{"type":"queued_command","prompt":%s,"commandMode":"prompt","origin":{"kind":"human"}}}`, c.id("q"), quoteJSON(text)))
}

func (c *transcriptChat) page(turns int) []proto.Item {
	c.mu.Lock()
	defer c.mu.Unlock()
	items, _, _ := c.file.PageTurns(0, turns, 2000)
	return items
}

// endWatchers lets the run watchers a failed test left behind time out, so the bubble ends and the failure is reported
// instead of "deadlock: main bubble goroutine has exited".
func endWatchers(t *testing.T) {
	t.Cleanup(func() {
		<-time.After(schedule.RunWatchTimeout + time.Hour)
		synctest.Wait()
	})
}

func chatFormats() map[string]bool { return map[string]bool{"claude": false, "codex": true} }

func stateSetArgs(key, text string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"run_key": key, "text": text})
	return b
}

// runKeyOf is the run key in a scheduled run's prompt, as the model reads it.
func runKeyOf(t *testing.T, prompt string) string {
	t.Helper()
	_, rest, ok := strings.Cut(prompt, "call schedule_state_set with run_key ")
	if !ok {
		t.Fatalf("the run's prompt has no state key: %q", prompt)
	}
	key, _, _ := strings.Cut(rest, " ")
	return key
}

// A task that keeps its conversation, four runs, and the user writing to it between runs 2 and 3, on the real page of a
// Claude and of a Codex transcript, with the real run and the real watcher: each run's own key is taken and saved (by
// the watcher, after its turn ended), and every earlier run's key is refused. The first run (a fresh chat) works too.
// However many messages the user sent after the run's prompt, the run may still stage its state.
func TestReusedChatEveryRunSavesItsOwnState(t *testing.T) {
	for name, codex := range chatFormats() {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				chat := newTranscriptChat(t, codex)
				node := newFakeHub().withMachine()
				node.page = chat.page
				s := New(Options{Hub: node, Logf: testLogf(t)})
				s.turnPoll, s.runRetry = time.Second, time.Minute
				endWatchers(t)
				setTasks(s, schedule.Task{ID: "patrol", Title: "Patrol", Prompt: "Report only new issues", Repeat: schedule.RepeatInterval,
					EveryMinutes: 30, Enabled: true})
				var keys []string
				for run := 1; run <= 4; run++ {
					if run == 3 {
						chat.user("how is it going?") // the user's own message, with the run before it as history
						chat.assistant("fine")
					}
					session, err := runNow(t, s, "patrol")
					if err != nil {
						t.Fatalf("run %d: %v", run, err)
					}
					prompt := node.lastSend(t)["text"].(string)
					key := runKeyOf(t, prompt)
					chat.user(prompt)
					node.setSessions("server", proto.Session{SessionID: session.SessionID, Status: proto.StatusWorking, State: proto.StateWorking})
					synctest.Wait()
					<-time.After(2 * s.turnPoll)
					synctest.Wait()
					chat.toolCall("a tool result in the turn")
					for range run { // up to four, which hid the run's prompt from the check of its key before
						chat.user("and one more thing")
						chat.assistant("sure")
					}
					note := fmt.Sprintf("cursor %d", run)
					if result, err := s.runTool(t.Context(), "server", session.SessionID, "schedule_state_set", stateSetArgs(key, note)); err != nil || !strings.Contains(result, "not yet saved") {
						t.Fatalf("run %d: its own key was refused: %q, %v", run, result, err)
					}
					for i, earlier := range keys {
						if _, err := s.runTool(t.Context(), "server", session.SessionID, "schedule_state_set", stateSetArgs(earlier, "stale")); err == nil || !strings.Contains(err.Error(), "no longer accepting state") {
							t.Fatalf("run %d: the key of run %d was not refused: %v", run, i+1, err)
						}
					}
					keys = append(keys, key)
					chat.assistant(fmt.Sprintf("New issue %d", run))
					node.setSessions("server", proto.Session{SessionID: session.SessionID, Status: proto.StatusDone, State: proto.StateIdle})
					<-time.After(3 * s.turnPoll)
					synctest.Wait()
					task, _ := taskByID(s, "patrol")
					if task.StateNote == nil || task.StateNote.Text != note || task.StateNote.Revision != uint64(run) {
						t.Fatalf("run %d: the watcher did not save its cursor: %+v", run, task.StateNote)
					}
				}
			})
		})
	}
}

// lastTurns, which the fake hub pages with, stops where the real PageTurns does: at the last prompt the node counts, so a
// reused scheduled chat's one-turn page holds the earlier runs too.
func TestLastTurnsPagesLikeTheNode(t *testing.T) {
	for format, codex := range chatFormats() {
		t.Run(format, func(t *testing.T) {
			chat := newTranscriptChat(t, codex)
			chat.user("question one")
			chat.assistant("a1")
			for run := 1; run <= 3; run++ {
				chat.user(fmt.Sprintf("⏰ patrol（定时任务，每 30 分钟）\n\nrun %d", run))
				chat.assistant("report")
			}
			chat.user("question two")
			chat.assistant("a2")
			chat.user("⏰ patrol（定时任务，每 30 分钟）\n\nrun 4")
			chat.assistant("report")
			all := chat.page(100)
			for turns := 1; turns <= 3; turns++ {
				real, fake := chat.page(turns), lastTurns(all, turns)
				if len(real) != len(fake) || real[0].ID != fake[0].ID {
					t.Fatalf("%d turns: the node's page has %d items from %q, the fake's %d from %q", turns, len(real), real[0].Text, len(fake), fake[0].Text)
				}
			}
			if page := chat.page(1); page[0].Text != "question two" || len(page) != 4 {
				t.Fatalf("the one-turn page starts at the last prompt the user wrote: %d items from %q", len(page), page[0].Text)
			}
		})
	}
}

// A manager that restarted finds the run's own prompt on the real page of both transcript formats, as the hub sends it,
// and takes no other run's, and no message that only quotes it, for it.
func TestAResumedRunFindsItsPromptOnTheRealPage(t *testing.T) {
	prompt := func(id string) string {
		task := schedule.Task{ID: "patrol", Title: "Patrol", Prompt: "Report only new issues", Repeat: schedule.RepeatInterval, EveryMinutes: 30, RunID: id}
		return prompts.MessageSourceText(schedule.TaskPrompt(task, time.Now(), time.Now(), time.UTC, false, true), schedule.TaskMessageSource(task))
	}
	for name, codex := range chatFormats() {
		for _, tc := range []struct {
			name  string
			build func(*transcriptChat)
			ended bool
		}{
			{"its own", func(c *transcriptChat) { c.user(prompt("run_a")); c.assistant("done") }, true},
			{"its own, then the user", func(c *transcriptChat) {
				c.user(prompt("run_a"))
				c.assistant("done")
				c.user("thanks")
				c.assistant("sure")
			}, true},
			{"another run's", func(c *transcriptChat) { c.user(prompt("run_b")); c.assistant("done") }, false},
			{"quoted by the user", func(c *transcriptChat) { c.user(prompts.ProtectUserMessage(prompt("run_a"))); c.assistant("ok") }, false},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					chat := newTranscriptChat(t, codex)
					tc.build(chat)
					node := newFakeHub().withMachine()
					node.page = chat.page
					node.setSessions("server", proto.Session{SessionID: "s1", Status: proto.StatusDone, State: proto.StateIdle, Assistant: true})
					s := New(Options{Hub: node, Logf: testLogf(t)})
					s.turnPoll = time.Second
					endWatchers(t)
					seedSchedule(s, scheduleSnapshot{tasks: []schedule.Task{{ID: "patrol", Title: "Patrol", Prompt: "x", Repeat: schedule.RepeatInterval, EveryMinutes: 30, At: time.Now().Add(time.Hour), Enabled: true}},
						runs: []schedule.ScheduleRun{{ID: "run_a", RefID: "patrol", Status: schedule.RunOK, Phase: schedule.PhaseRunning, At: time.Now(), MachineID: "server", SessionID: "s1"}}})
					s.sched.RunDue(t.Context(), time.Now())
					<-time.After(10 * s.turnPoll)
					synctest.Wait()
					if _, runs := scheduleState(s); (runs[0].Phase == "") != tc.ended {
						t.Fatalf("settled = %v, want %v", runs[0].Phase == "", tc.ended)
					}
				})
			})
		}
	}
}
