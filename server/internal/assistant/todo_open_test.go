package assistant

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

// openTaskBoard gives one request n working children on the same computer.
// One in ten workers has a pending question, alongside unrelated questions.
func openTaskBoard(n int) *Service {
	d := newFleetDevs()
	d.add("box", "Computer")
	s := manyTodosOn(n, Options{Hub: newFakeHub(), Devices: d})
	rows := reopenForBench(s)
	for i := range rows {
		rows[i].Status, rows[i].State = proto.StatusWorking, proto.StateWorking
	}
	d.setSessions("box", rows)
	now := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	s.tview.now = func() time.Time { return now }
	edit := s.todos.Edit()
	for _, t := range edit.Entries() {
		t.PartOf, t.Check = "todo_root", nil
		t.Supervision.State, t.Supervision.Reviews = "", nil
		edit.ActivateAgent([2]string{"box", t.Agents[0].SessionID}, t.ID)
	}
	edit.Put("todo_root", &Todo{ID: "todo_root", Title: "Fix login", Origin: "conv1", CreatedAt: now.Add(-25 * time.Hour), UpdatedAt: now, Supervision: &Supervision{Supervisor: "conv1"}})
	edit.Close()
	holdCardsForBench(s, n/10)
	for _, p := range s.fleet.interactions {
		p.ix.CreatedAt, p.ix.ExpiresAt = now, now.Add(time.Hour)
	}
	return s
}

func BenchmarkOpenTaskReads(b *testing.B) {
	for _, n := range []int{128, 512} {
		b.Run(fmt.Sprintf("workers=%d", n), func(b *testing.B) {
			s := openTaskBoard(n)
			for _, tool := range []string{"todo_list", "todo_get"} {
				b.Run(tool, func(b *testing.B) {
					args := json.RawMessage(`{}`)
					if tool == "todo_get" {
						args = json.RawMessage(`{"id":"todo_root"}`)
					}
					var text string
					var err error
					for b.Loop() {
						text, err = s.toolTodo(b.Context(), "box", "", tool, args)
						if err != nil {
							b.Fatal(err)
						}
					}
					if !strings.Contains(text, "todo_root") {
						b.Fatalf("missing parent in %s", text)
					}
					b.ReportMetric(float64(len(text)), "output-B")
				})
			}
			b.Run("board_diff", func(b *testing.B) {
				book := turnctx.New(s.tview.now)
				title := "Test login"
				for b.Loop() {
					edit := s.todos.Edit()
					root := edit.Item("todo_root")
					title, root.Title = root.Title, title
					edit.Close()
					rows := s.mainBoardRows(b.Context())
					block, rev := book.BoardTurn("conv1", rows)
					if len(rows) != n+1 || block == "" || len(block) > turnctx.BoardBytes {
						b.Fatalf("%d rows, board %q", len(rows), block)
					}
					book.BoardDelivered("conv1", []assistantwire.ViewErrorReceipt{{ItemID: turnctx.BoardReceipt, Digest: rev}})
				}
			})
		})
	}
}

func TestSubtaskRosterReadsEachMachineOnceAndKeepsUnlistedWorkers(t *testing.T) {
	s := openTaskBoard(128)
	d := s.devs.(*fleetDevs)
	d.add("private", "Private").trust = "work"
	d.add("other", "Other")
	d.setSessions("other", []proto.Session{{SessionID: "s000000", Status: proto.StatusIdle}})
	at := s.todoViewNow()
	s.hub.(*fakeHub).hello.SessionDeletions = sessionlist.ByMachine{"box": {"s000001": at, "gone": at}}
	edit := s.todos.Edit()
	child := edit.Item("todo_bench000000")
	child.Agents = append([]TodoAgent{{MachineID: "other", SessionID: "s000000"}}, child.Agents...)
	child.Agents = append(child.Agents,
		TodoAgent{MachineID: "private", SessionID: "secret"},
		TodoAgent{MachineID: "box", SessionID: "gone"},
		TodoAgent{MachineID: "box", SessionID: "old", ReleasedAt: &at},
		TodoAgent{MachineID: "box", SessionID: "lead", Source: sourceLeader})
	edit.Close()

	root := Todo{ID: "todo_root"}
	rows := s.openSubtaskReadings(t.Context(), root, nil)
	if len(rows) != 128 || rows[0].State != proto.StatusWorking || !slices.Equal(rows[0].Sessions, []string{"other/s000000", "box/s000000"}) ||
		rows[1].State != "open" || len(rows[1].Sessions) != 0 {
		t.Fatalf("unexpected roster: %+v", rows[:min(2, len(rows))])
	}
	if d.machines["box"].lists != 1 || d.machines["other"].lists != 1 || d.machines["private"].lists != 0 {
		t.Fatalf("machine reads: box=%d other=%d private=%d", d.machines["box"].lists, d.machines["other"].lists, d.machines["private"].lists)
	}
	d.setSessions("box", nil)
	next := s.openSubtaskReadings(t.Context(), root, nil)
	if next[0].State != proto.StatusIdle || !slices.Equal(next[0].Sessions, rows[0].Sessions) ||
		next[2].State != "open" || !slices.Equal(next[2].Sessions, []string{"box/s000002"}) {
		t.Fatalf("roster after the inventory changed: %+v", next[:3])
	}
}
