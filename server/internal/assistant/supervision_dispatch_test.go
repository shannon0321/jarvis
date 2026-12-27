package assistant

import (
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Run the production clocks, including the notification delay and the durable relay's owner-turn gate.
func TestMainReviewDispatch(t *testing.T) {
	for _, scenario := range []string{"idle report", "stop", "burst", "busy", "background", "open turn"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				f := newFakeHub().withMachine()
				f.ownModels, f.known["conv1"] = true, true
				f.hello.DoneDelayMS = time.Minute.Milliseconds()
				f.setSessions("box")
				main := proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusIdle}
				f.setSessions("server", main)
				s := newStorelessService(t, f)
				t.Cleanup(s.fleet.q.Close)
				setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
				task := planWithTool(t, s, f, map[string]any{
					"title": "Check build", "prompt": "Verify the build.", "machine": "box", "cwd": "/code/app",
					"supervisor": false, "done_when": []string{"Build verified"},
				})
				s.toldRecipient("conv1", time.Now())
				if scenario == "busy" {
					main.Status = proto.StatusWorking
					f.setSessions("server", main)
					s.UserSpoke(ctx, SessionRef{MachineID: "server", SessionID: "conv1"})
					s.ownerRoundsSeen([]proto.Session{main})
				}
				worker := workerRow(task.Agents[0], proto.StatusWorking, time.Now())
				turn := proto.TurnState{ID: "turn", StartedAt: time.Now().Add(time.Second), Open: true}
				worker.Facets = &proto.SessionFacets{Turn: &turn}
				if scenario == "background" || scenario == "stop" {
					worker.Facets = nil
				}
				f.setSessions("box", worker)
				s.taskWorking(ctx, "box", worker.SessionID)
				synctest.Wait()
				stopped := worker
				stopped.Status, stopped.State, stopped.LastText = proto.StatusIdle, proto.StateIdle, "Checked the output and the archive."
				if scenario != "open turn" && worker.Facets != nil {
					stopped.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: turn.ID, StartedAt: turn.StartedAt}}
				}
				rows := []proto.Session{stopped}
				ids := []string{task.ID}
				if scenario == "burst" {
					other, err := s.createTodo(ctx, "Test packaging", "Check the archive.", "conv1", "")
					if err != nil {
						t.Fatal(err)
					}
					if err := s.superviseTodo(ctx, other.ID, "conv1", nil, 0); err != nil {
						t.Fatal(err)
					}
					peer := stopped
					peer.SessionID, peer.LastText = "second", "Verified the archive."
					if err := s.linkTodoAgentWithSource(ctx, other.ID, "box", peer.SessionID, "Builder", peer.Cwd, peer.Agent, "", "manual", ""); err != nil {
						t.Fatal(err)
					}
					rows = append(rows, peer)
					ids = append(ids, other.ID)
				}
				report := scenario != "burst" && scenario != "stop"
				if report {
					switch scenario {
					case "idle report":
						f.setSessions("box", stopped)
					case "background":
						held := stopped
						held.BackgroundWorking = true
						f.setSessions("box", held)
					}
					res := s.agentTool(ctx, "box", worker.SessionID, "report_to_supervisor", mustJSON(map[string]any{
						"kind": "done", "text": "Verified the build.", "evidence": []string{"All checks passed."},
					}))
					if res.IsError {
						t.Fatal(resultText(res))
					}
					if scenario != "idle report" {
						elapse(2 * time.Second)
						if len(f.notices()) != 0 || s.queuedFor("conv1") != 0 {
							t.Fatal("reported completion before the worker settled")
						}
					}
				}
				f.setSessions("box", rows...)
				if scenario == "open turn" {
					f.setItems(proto.Item{ID: "final", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: stopped.LastText + " Full verification details."})
				}
				switch scenario {
				case "idle report": // no further session update
				case "stop": // no turn facet and no report
					s.TurnEnded(ctx, SessionRef{MachineID: "box", SessionID: worker.SessionID})
				default:
					var wg sync.WaitGroup
					for _, row := range rows {
						wg.Go(func() { s.taskStageSessions(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{row}}) })
					}
					wg.Wait()
				}
				synctest.Wait()
				elapse(100 * time.Millisecond)
				if len(f.notices()) != 0 || s.queuedFor("conv1") != 0 {
					t.Fatal("first arrival skipped burst gathering")
				}
				elapse(600 * time.Millisecond)
				if scenario == "busy" {
					q := queuedRelays(s, "conv1")
					if len(q) != 1 || q[0].MidTurn || len(f.notices()) != 0 {
						t.Fatalf("busy Main needs one between-turn delivery, queued=%d", len(q))
					}
					s.reviewStoppedWorkers(ctx, task)
					main.Status = proto.StatusIdle
					f.setSessions("server", main)
					s.ownerRoundsSeen([]proto.Session{main})
					s.drainRelays("server", []proto.Session{main})
					synctest.Wait()
				}
				sends := assistantSendsTo(f, "conv1")
				if len(sends) != 1 || sends[0][assistantwire.SupervisionMidTurnParam] == true {
					t.Fatalf("got %d sends within 700ms, want one between turns", len(sends))
				}
				body := sends[0]["text"].(string)
				for _, id := range ids {
					if !strings.Contains(body, id) {
						t.Fatalf("missing task %s", id)
					}
				}
				if strings.Count(body, "signal=worker_stopped") != len(ids) || !strings.Contains(body, stopped.LastText) {
					t.Fatalf("missing or repeated worker review: %s", body)
				}
				if scenario == "open turn" && !strings.Contains(body, "Full verification details.") {
					t.Fatal("the short report displaced the worker's final reply")
				}
				if report && !strings.Contains(body, "All checks passed.") {
					t.Fatal("report evidence lost")
				}
				s.taskStageSessions(ctx, DeviceSessions{MachineID: "box", Sessions: rows})
				s.taskTurnSettled(ctx, "box", worker.SessionID)
				elapse(2 * time.Minute)
				if len(f.notices()) != 1 || s.queuedFor("conv1") != 0 {
					t.Fatal("late settlement or replay sent the review again")
				}
			})
		})
	}
}

// A question can join a capable turn without carrying a worker review into it.
func TestMainReviewKeepsUrgentQuestionsSeparate(t *testing.T) {
	for _, together := range []bool{false, true} {
		s, f, task := newSupervisedService(t)
		ctx := t.Context()
		freezeDigestTimers(ctx, s)
		setSupervisorWorking(f)
		row := workerRow(task.Agents[0], proto.StatusIdle, time.Now())
		f.setSessions("box", row)
		s.workerStop(ctx, task, row, "turn", "Verified.", false)
		if !together {
			s.sendDigest(ctx)
		}
		s.signal(superviseSignal{Todo: task.ID, Kind: sigWorkerInput, Key: "ask", Report: upReportQuestion, Detail: "Which package?"})
		s.sendDigest(ctx)
		b := &s.relays
		b.mu.Lock()
		i, _ := b.pickLocked("conv1", time.Now(), true, true)
		q := b.st.Queue["conv1"]
		b.mu.Unlock()
		if len(q) != 2 || i < 0 || !q[i].MidTurn || q[i].MainReview || !q[1-i].MainReview || q[1-i].MidTurn {
			t.Fatalf("together=%t: running Main picked relay %d from %d", together, i, len(q))
		}
	}
}

func TestReworkedWorkerDoesNotInheritAnEarlierReportAfterRestart(t *testing.T) {
	ctx, db := t.Context(), todoTestDB(t)
	s, f, task := newSupervisedServiceOn(t, db)
	freezeDigestTimers(ctx, s)
	row := workerRow(task.Agents[0], proto.StatusWorking, time.Now())
	row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "reused", StartedAt: time.Now(), Open: true}}
	f.setSessions("box", row)
	s.taskWorking(ctx, "box", row.SessionID)
	if r := s.agentTool(ctx, "box", row.SessionID, "report_to_supervisor", mustJSON(map[string]any{
		"kind": "done", "text": "First round", "evidence": []string{"First evidence"},
	})); r.IsError {
		t.Fatal(resultText(r))
	}
	if _, err := reviewErr(s, task.ID, reworkOneGap(task.ID, "Verify again")); err != nil {
		t.Fatal(err)
	}
	s, f = newQuietServiceOn(t, db)
	reloadTodos(t, s)
	freezeDigestTimers(ctx, s)
	row.Status, row.State, row.LastText = proto.StatusIdle, proto.StateIdle, "Second round"
	row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "reused", StartedAt: time.Now()}}
	f.setSessions("box", row)
	s.workerTurnSettled(ctx, "box", row)
	s.sendDigest(ctx)
	if got := strings.Join(f.notices(), "\n"); !strings.Contains(got, "Second round") || strings.Contains(got, "First evidence") {
		t.Fatalf("wrong evidence after rework: %s", got)
	}
}

func TestMainReviewSharesIdleDigestWithFault(t *testing.T) {
	s, f, task := newSupervisedService(t)
	ctx := t.Context()
	freezeDigestTimers(ctx, s)
	row := workerRow(task.Agents[0], proto.StatusIdle, time.Now())
	f.setSessions("box", row)
	s.workerStop(ctx, task, row, "turn", "Verified.", false)
	s.signal(superviseSignal{Todo: task.ID, Kind: sigWorkerFault, Key: "start", FaultKind: "start_failed", Detail: "A start failed."})
	s.sendDigest(ctx)
	got := f.notices()
	if len(got) != 1 || !hasSignal(got[0], sigWorkerStopped) || !hasSignal(got[0], sigWorkerFault) || s.queuedFor("conv1") != 0 {
		t.Fatalf("idle Main needs one combined digest, got %q", got)
	}
}
