package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type slowToolFleet struct {
	*fleetDevs
	started int
}

func (d *slowToolFleet) Notify(devicewire.NodeEvent) {
	d.started++
	<-time.After(9 * time.Second)
}

func TestManagerToolDrainUnderSustainedTraffic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &slowToolFleet{fleetDevs: newFleetDevs()}
		d.add("mac", "Computer")
		s := New(Options{Hub: newFakeHub(), Devices: d})
		b := &BusHub{svc: s}
		ctx := t.Context()
		start := time.Now()
		var completed, refused atomic.Int32
		send := func(i int) {
			params := fmt.Appendf(nil, `{"name":"unknown","args":{},"wait_updates":true,"call_id":"10000000-0000-4000-8000-%012d","attempt":"attempt-%d","reload_retry":true}`, i, i)
			out, handled, err := b.HandleNodeRequest(ctx, s, "mac", "mcp.call", params)
			if handled && assistantwire.IsReloadRefusal(err) {
				refused.Add(1)
				return
			}
			if res, ok := out.(proto.ToolResult); !handled || err != nil || !ok || !res.IsError {
				t.Errorf("lost tool failure: %#v, handled=%t, err=%v", out, handled, err)
			}
			completed.Add(1)
		}
		go send(0)
		synctest.Wait()
		resume := b.PauseTools(s)
		var switched time.Duration
		for i := 1; i <= 12; i++ {
			if switched == 0 {
				probe, cancel := context.WithTimeout(ctx, 2*time.Second)
				commit, _ := b.Idle(probe, s, nil, func(string) bool { return true })
				cancel()
				if commit != nil && commit() {
					switched = time.Since(start)
					resume()
				}
			}
			go send(i)
			synctest.Wait()
			<-time.After(time.Second)
			synctest.Wait()
		}
		t.Logf("at 12s: switched=%v started=%d completed=%d refused=%d", switched, d.started, completed.Load(), refused.Load())
		if switched != 9*time.Second || d.started != 1 || completed.Load() != 1 || refused.Load() != 12 {
			t.Fatal("the predecessor must finish only its admitted call")
		}
		b.ResumeAdmission(s)
		send(1)
		if d.started != 2 || completed.Load() != 2 {
			t.Fatal("an aborted handover left the predecessor fenced")
		}
	})
}

func TestManagerReloadFencesNodeAdmissionAndReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{Hub: newFakeHub(), Devices: newFleetDevs()})
		b := &BusHub{svc: s}
		probe := func() func() bool {
			commit, _ := b.Idle(t.Context(), s, nil, func(string) bool { return true })
			return commit
		}
		first := probe()
		if !s.taskStarting.BeginEffect() {
			t.Fatal("start refused before commit")
		}
		if first == nil || first() || probe() != nil {
			t.Fatal("a start racing an idle observation was overlooked")
		}
		s.taskStarting.Finish()
		before := probe()
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		peer := rpc.New("h", server)
		peer.TrackReplies = true
		peer.OnRequest = func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
			res, _, err := b.HandleNodeRequest(ctx, s, "mac", method, raw)
			return res, err
		}
		go peer.Serve(t.Context(), server)
		if err := json.NewEncoder(client).Encode(map[string]any{"method": "mcp.call", "id": "n1", "params": map[string]string{"name": "unknown"}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if probe() != nil {
			t.Fatal("released the call while the reply was blocked")
		}
		var reply struct{ Result proto.ToolResult }
		if err := json.NewDecoder(client).Decode(&reply); err != nil || !reply.Result.IsError {
			t.Fatalf("lost the tool failure: %+v, %v", reply, err)
		}
		synctest.Wait()
		if before == nil || before() {
			t.Fatal("an intervening node call must invalidate a quiet observation")
		}
		if fresh := probe(); fresh == nil || !fresh() {
			t.Fatal("could not hand over after the reply")
		}
	})
}

func TestReloadProtectsQueuedStartsUntilWithdrawal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f, _ := admissionHub(t)
		refuseDuringDrain(f)
		p, _ := queuedStart(t, s, "busy")
		f.failStart = nil
		due := time.Now().Add(-time.Second)
		if err := s.patchPlanTask(t.Context(), p.ID, 0, func(pt *PlanTask) { pt.Queue.NextAt = due }); err != nil {
			t.Fatal(err)
		}
		b := &BusHub{svc: s}
		pause := b.PauseTools(s)
		probe, why := b.Idle(t.Context(), s, nil, func(string) bool { return true })
		if probe == nil || !probe() {
			t.Fatalf("could not commit: %s", why)
		}
		pause()
		s.sweepAdmissionQueue(t.Context())
		synctest.Wait()
		before, err := s.loadPlan(t.Context(), p.ID)
		if err != nil || before.Tasks[0].Queue == nil || !before.Tasks[0].Queue.NextAt.Equal(due) || len(taskStartMachines(f)) != 1 {
			t.Fatalf("queue mutated through closed admission: starts=%d err=%v", len(taskStartMachines(f)), err)
		}
		b.ResumeAdmission(s)
		s.sweepAdmissionQueue(t.Context())
		synctest.Wait()
		if n := len(taskStartMachines(f)); n != 2 {
			t.Fatalf("starts after withdrawal: %d", n)
		}
	})
}

func TestReloadKeepsLegacyAndCompletionCalls(t *testing.T) {
	s := New(Options{Hub: newFakeHub(), Devices: newFleetDevs()})
	b := &BusHub{svc: s}
	resume := b.PauseTools(s)
	defer resume()
	for _, raw := range []string{
		`{"name":"example"}`,
		`{"name":"example","attempt":"legacy-attempt"}`,
		`{"name":"interaction_answer","attempt":"reply-attempt","reload_retry":true}`,
		`{"name":"decision_complete","attempt":"reply-attempt","reload_retry":true}`,
		`{"name":"report_to_supervisor","attempt":"reply-attempt","reload_retry":true}`,
	} {
		if _, _, err := b.HandleNodeRequest(t.Context(), s, "mac", "mcp.call", []byte(raw)); assistantwire.IsReloadRefusal(err) {
			t.Errorf("refused %s", raw)
		}
	}
}

func TestReloadWaitsForRefusalWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{Hub: newFakeHub(), Devices: newFleetDevs()})
		b := &BusHub{svc: s}
		resume := b.PauseTools(s)
		defer resume()
		resident := func(string) bool { return true }
		claim, _ := b.Idle(t.Context(), s, nil, resident)
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		p := rpc.New("h", server)
		p.TrackReplies = true
		p.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			out, _, err := b.HandleNodeRequest(ctx, s, "mac", method, params)
			return out, err
		}
		go p.Serve(t.Context(), server)
		if _, err := fmt.Fprintln(client, `{"method":"mcp.call","id":"n1","params":{"name":"example","attempt":"retry-attempt","reload_retry":true}}`); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if claim == nil || claim() {
			t.Fatal("committed across a pending refusal")
		}
		if claim, _ := b.Idle(t.Context(), s, nil, resident); claim != nil {
			t.Error("blocked refusal write looked idle")
		}
		var reply struct{ Error *rpc.Error }
		if err := json.NewDecoder(client).Decode(&reply); err != nil || reply.Error == nil || !assistantwire.IsReloadRefusal(reply.Error) {
			t.Fatalf("expected explicit retry evidence: %v %v", reply, err)
		}
		synctest.Wait()
		if claim, _ := b.Idle(t.Context(), s, nil, resident); claim == nil || !claim() {
			t.Fatal("did not drain after writing refusal")
		}
	})
}

func TestManagerHandoverStopsIndependentStarts(t *testing.T) {
	freeze := func(t *testing.T, s *Service) func() {
		b := &BusHub{svc: s}
		release := b.PauseTools(s)
		commit, why := b.Idle(t.Context(), s, nil, func(string) bool { return true })
		if commit == nil || !commit() {
			t.Fatalf("failed to reserve: %s", why)
		}
		release()
		return func() { b.ResumeAdmission(s) }
	}
	t.Run("prerequisite", func(t *testing.T) {
		e := newTodoEnv(t, nil)
		dep, _, _ := queuedAfterTask(t, e)
		resume := freeze(t, e.s)
		if _, err := e.s.editTodo(t.Context(), dep.ID, dbTodoDoneEdit(true)); err != nil {
			t.Fatal(err)
		}
		e.s.sweepTodoAfterReady(t.Context())
		requestTestIdle(t, e.s)
		if got := len(taskStartMachines(e.f)); got != 0 {
			t.Errorf("started while reserved: %d", got)
		}
		resume()
		e.s.sweepTodoAfterReady(t.Context())
		requestTestIdle(t, e.s)
		if got := len(taskStartMachines(e.f)); got != 1 {
			t.Errorf("starts after resume: %d", got)
		}
	})
	t.Run("supervisor", func(t *testing.T) {
		s, f, todo := autoRequest(t)
		requestTestIdle(t, s)
		resume := freeze(t, s)
		s.seatAgent(t.Context(), todo)
		requestTestIdle(t, s)
		if f.agentCount() != 1 {
			t.Errorf("supervisor started while reserved: %d agents", f.agentCount())
		}
		resume()
		s.seatAgent(t.Context(), todo)
		requestTestIdle(t, s)
		if f.agentCount() != 2 {
			t.Errorf("agents after resume: %d", f.agentCount())
		}
	})
}

func TestHandoverTracksPostCommitRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{Hub: newFakeHub(), Devices: newFleetDevs()})
		b := &BusHub{svc: s}
		commit, _ := b.Idle(t.Context(), s, nil, func(string) bool { return true })
		if commit == nil || !commit() {
			t.Fatal("could not commit")
		}
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		p := rpc.New("h", server)
		p.TrackReplies = true
		p.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			out, _, err := b.HandleNodeRequest(ctx, s, "box", method, params)
			return out, err
		}
		go p.Serve(t.Context(), server)
		for _, raw := range []string{`{"name":"legacy"}`, `{"name":"tool","attempt":"first-attempt","reload_retry":true}`} {
			if _, err := fmt.Fprintf(client, "{\"method\":\"mcp.call\",\"id\":\"n1\",\"params\":%s}\n", raw); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if b.nodeAnswering != 1 {
				t.Error("shutdown cannot see blocked refusal")
			}
			var reply struct{ Error *rpc.Error }
			if err := json.NewDecoder(client).Decode(&reply); err != nil || reply.Error == nil || !assistantwire.IsReloadRefusal(reply.Error) {
				t.Fatalf("missing refusal: %+v %v", reply, err)
			}
			synctest.Wait()
			if b.nodeAnswering != 0 {
				t.Fatal("write did not drain")
			}
		}
	})
}
