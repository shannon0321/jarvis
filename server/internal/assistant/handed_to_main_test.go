package assistant

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// givenToMain is one kind of question in spec/fixtures/cockpit/handed_over.json: what the page's button says to Main, and the
// to-do's row of GET /api/v1/todos while it asks the owner, while Main has it, and once it asks anew. The page replays the
// rows and sends the message (web/src/views/cockpit/HandOver.test.tsx).
type givenToMain struct {
	Message  string         `json:"message"`
	Asks     map[string]any `json:"asks"`
	WithMain map[string]any `json:"with_main"`
	AsksAnew map[string]any `json:"asks_anew"`
}

const (
	givenToMainFile = "../../../spec/fixtures/cockpit/handed_over.json"
	givenToMainID   = "todo_1" // the to-do's id there
)

// A to-do that did not start or was cut off, given to Main by the owner, is with Main until its turn ends: then, if nothing
// changed, it is the owner's again, as it is at once when the message is refused, Main's computer goes away or the to-do
// fails anew. Each change of hands tells the apps.
func TestAFailureTheOwnerGivesMainIsMainsUntilItAnswers(t *testing.T) {
	fixture := map[string]givenToMain{}
	if raw, err := os.ReadFile(givenToMainFile); err != nil {
		t.Fatal(err)
	} else if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for kind, setUp := range map[string]func(*testing.T) (s *Service, f *fakeHub, id string, failAnew func()){
		"failed_start": func(t *testing.T) (*Service, *fakeHub, string, func()) {
			s, f, _ := failedStartReviewService(t, false)
			why := errors.New("No room on the computer")
			todo := reviewTestTask(t, s, f, map[string]any{"title": "Archive the logs"}, why)
			return s, f, todo.ID, func() {
				failed := *todoNow(s, todo.ID).StartFailedAt
				f.mu.Lock()
				f.failStart = why
				f.mu.Unlock()
				if status, body := serveJSON(t, s, "POST", "/api/v1/todos/"+todo.ID+"/retry", "en", "{}"); status != 200 {
					t.Fatalf("retry: %d %v", status, body)
				}
				waitFor(t, "the start to fail again", func() bool {
					at := todoNow(s, todo.ID).StartFailedAt
					return at != nil && at.After(failed)
				})
			}
		},
		"interrupted": func(t *testing.T) (*Service, *fakeHub, string, func()) {
			s, f := newQuietService(t)
			id := listedID(t, s, `{"title":"Archive the logs"}`)
			if err := s.linkTodoAgentWithSource(t.Context(), id, "mac", "worker", "Archive the logs", "/code/web", "claude", "", "manual", ""); err != nil {
				t.Fatal(err)
			}
			cut := func() {
				at := time.Now().UTC()
				f.setSessions("mac", proto.Session{SessionID: "worker", MachineID: "mac", Title: "Archive the logs", Status: proto.StatusIdle,
					State: proto.StateUnread, TurnError: "API Error: 500 internal error", UpdatedAt: at, StateSince: at, CompletedAt: &at})
			}
			cut()
			return s, f, id, cut
		},
	} {
		t.Run(kind, func(t *testing.T) {
			s, f, id, failAnew := setUp(t)
			main := SessionRef{MachineID: "server", SessionID: "conv1"}
			mainIs := func(status string) {
				f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: status})
			}
			// listed is the row as it is now, whose has to be its next actor.
			listed := func(when, whose string) (row, view map[string]any) {
				t.Helper()
				row = listedTodos(t, s)[id]
				if view = row["view"].(map[string]any); view["next_actor"] != whose {
					t.Fatalf("%s the move is not %s's: %v", when, whose, view)
				}
				return row, view
			}
			// after is listed once change was made, which has to tell the apps.
			after := func(when, whose string, change func()) (row, view map[string]any) {
				t.Helper()
				todosTold(t, s)
				before := todosEvents(f)
				change()
				todosTold(t, s)
				if todosEvents(f) == before {
					t.Fatalf("%s the apps were not told", when)
				}
				return listed(when, whose)
			}
			give := func(message string) func() {
				return func() {
					s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: main, ClientMsgID: message,
						Text: strings.ReplaceAll(fixture[kind].Message, givenToMainID, id)})
				}
			}
			const owner, mains = assistantwire.TodoNextActorOwner, assistantwire.TodoNextActorMain
			s.TurnEnded(t.Context(), main) // the one the test's service begins with

			asks, asked := listed("at first", owner)
			after("given to Main,", mains, give("m1"))
			after("refused,", owner, func() {
				s.ConversationSent(t.Context(), ConversationSent{MachineID: main.MachineID, SessionID: main.SessionID, ClientMsgID: "m1", Outcome: assistantwire.ConversationFailed})
			})
			after("sent again,", mains, give("m1"))
			withMain, _ := after("on Main's turn", mains, func() { mainIs(proto.StatusWorking); s.TurnStarted(t.Context(), main) })
			mainIs(proto.StatusUnknown)
			listed("with Main's computer away", owner)
			mainIs(proto.StatusWorking)
			listed("with Main's computer back", mains)
			if _, view := after("after Main's turn", owner, func() { mainIs(proto.StatusIdle); s.TurnEnded(t.Context(), main) }); !reflect.DeepEqual(view, asked) {
				t.Fatalf("Main changed nothing, yet the question is another: %v, was %v", view, asked)
			}

			after("given once more,", mains, give("m2"))
			mainIs(proto.StatusWorking)
			s.TurnStarted(t.Context(), main)
			failAnew()
			anew, view := listed("failed anew on Main's turn,", owner)
			if view["reason"] != asked["reason"] || view["since"] == asked["since"] {
				t.Fatalf("failed anew: %v, was %v", view, asked)
			}
			got := givenToMain{Message: fixture[kind].Message, Asks: asks, WithMain: withMain, AsksAnew: anew}
			got.settle(t, id)
			if want := fixture[kind]; !reflect.DeepEqual(got, want) {
				if os.Getenv("UPDATE_GOLDEN") == "" {
					t.Fatalf("%s is not what the route lists (UPDATE_GOLDEN=1 writes it):\n%s\nwant\n%s", givenToMainFile, asJSON(t, got), asJSON(t, want))
				}
				fixture[kind] = got
				if err := os.WriteFile(givenToMainFile, append(asJSON(t, fixture), '\n'), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// Main's computer goes away on the turn that has the question, which no write to the to-do and no run of its own shows: the
// apps are told, and told again once Main is back at it.
func TestTheAppsHearThatMainWentAwayWithAQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ft := newFleetTestNoStore(t)
		t.Cleanup(func() { ft.s.fleet.q.Close() })
		s, m := ft.s, SessionRef{MachineID: "mac", SessionID: "main"}
		setSettings(t, s, func(v *Settings) { v.Main, v.MainMachineID = m.SessionID, m.MachineID })
		device, _ := s.fleetMachine(m.MachineID)
		row := func(status string) proto.Session {
			return proto.Session{SessionID: m.SessionID, Agent: "claude", Cwd: device.assistantCwd(), Status: status}
		}
		told := func(when, whose string, change func()) {
			t.Helper()
			before := todosEvents(ft.f)
			change()
			elapse(todoViewSettle + todosSettle)
			if todosEvents(ft.f) == before {
				t.Fatalf("%s the apps were not told", when)
			}
			for _, todo := range listedTodos(t, s) {
				if view := todo["view"].(map[string]any); view["next_actor"] != whose {
					t.Fatalf("%s the move is not %s's: %v", when, whose, view)
				}
			}
		}
		ft.sessions(m.MachineID, row(proto.StatusIdle))
		id := listedID(t, s, `{"title":"Archive the logs"}`)
		elapse(time.Minute)
		told("once its start failed", assistantwire.TodoNextActorOwner, func() {
			if err := s.failTodo(t.Context(), id, "No room on the computer"); err != nil {
				t.Fatal(err)
			}
		})
		elapse(time.Minute)
		told("on Main's turn", assistantwire.TodoNextActorMain, func() {
			s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: m, ClientMsgID: "m1", Text: `<persona-context kind="context" todo_id="` + id + `"></persona-context> Fix it.`})
			ft.sessions(m.MachineID, row(proto.StatusWorking))
		})
		told("with Main's computer away", assistantwire.TodoNextActorOwner, func() {
			ft.d.setSessions(m.MachineID, []proto.Session{row(proto.StatusUnknown)})
			s.NodeDetached(m.MachineID)
		})
		told("with Main back", assistantwire.TodoNextActorMain, func() { ft.sessions(m.MachineID, row(proto.StatusWorking)) })
	})
}

func asJSON(t *testing.T, v any) []byte {
	t.Helper()
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSpace(out.Bytes())
}

var listedTimeRe = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z`)

// settle leaves out what the question does not read, and settles the rows.
func (g *givenToMain) settle(t *testing.T, id string) {
	t.Helper()
	rows := []*map[string]any{&g.Asks, &g.WithMain, &g.AsksAnew}
	for _, row := range rows {
		for _, key := range []string{"brief", "lineage", "notes", "plan_id", "supervision"} {
			delete(*row, key)
		}
	}
	settleRows(t, id, rows...)
}

// settleRows makes the rows the same in every run: the to-do's id is givenToMainID, and the times stand a minute apart in
// their order.
func settleRows(t *testing.T, id string, rows ...*map[string]any) {
	t.Helper()
	raw := string(asJSON(t, rows))
	times := map[string]time.Time{}
	for _, at := range listedTimeRe.FindAllString(raw, -1) {
		times[at], _ = time.Parse(time.RFC3339Nano, at)
	}
	order := slices.SortedFunc(maps.Keys(times), func(a, b string) int { return times[a].Compare(times[b]) })
	raw = listedTimeRe.ReplaceAllStringFunc(strings.ReplaceAll(raw, id, givenToMainID), func(at string) string {
		return time.Date(2026, 11, 10, 8, slices.Index(order, at), 0, 0, time.UTC).Format(time.RFC3339)
	})
	var settled []map[string]any
	if err := json.Unmarshal([]byte(raw), &settled); err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		*row = settled[i]
	}
}

// listedID makes a to-do by hand and has its id.
func listedID(t *testing.T, s *Service, body string) string {
	t.Helper()
	status, res := serveJSON(t, s, "POST", "/api/v1/todos", "en", body)
	todo, _ := res["todo"].(map[string]any)
	id, _ := todo["id"].(string)
	if status != 200 || id == "" {
		t.Fatalf("create: %d %v", status, res)
	}
	return id
}

// todosEvents counts the {"type":"todos"} the apps got.
func todosEvents(f *fakeHub) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, e := range f.events {
		if e == "todos" {
			n++
		}
	}
	return n
}

// The Main composer sends this same message in MentionSessions.test.tsx. The exact pointer
// reaches the model, but only the separate task address gives Main a pending question.
func TestMainReceivesTaskMentionWithoutTakingOver(t *testing.T) {
	s, _ := newQuietService(t)
	raw, err := os.ReadFile("../../../spec/fixtures/cockpit/task_mention.txt")
	if err != nil {
		t.Fatal(err)
	}
	const address = `<persona-context kind="context" todo_id="todo_report"></persona-context>`
	message := address + "\n" + strings.TrimSpace(string(raw))
	out, err := s.SendParams(t.Context(), SendParams{MachineID: "server", SessionID: "conv1", Params: map[string]any{"text": message}})
	if err != nil {
		t.Fatal(err)
	}
	text := out["text"].(string)
	if out["is_main"] != true || !strings.HasSuffix(text, message) {
		t.Fatalf("Main lost the task context: %v", out)
	}
	quote := leadingContextRe.FindStringSubmatch(string(raw))
	var pointer struct {
		ID    string `json:"todo_id"`
		Title string `json:"title"`
	}
	if len(quote) != 3 || json.Unmarshal([]byte(quote[2]), &pointer) != nil || pointer.ID != "todo_map" || pointer.Title != "Weather & maps todo_0123456789abcdef" {
		t.Fatalf("invalid task pointer: %s", raw)
	}
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "server", SessionID: "conv1"}, ClientMsgID: "compare", Text: message})
	if turn, ok := s.turnCtx.Current("conv1"); !ok || !strings.HasSuffix(turn.OwnerText(), message) {
		t.Fatalf("Main's turn lost the task mention: %q", turn.OwnerText())
	}
	handed := s.handedTo("conv1")
	if _, ok := handed["todo_report"]; !ok || len(handed) != 1 {
		t.Fatalf("only the attached task belongs to Main: %v", handed)
	}
}
