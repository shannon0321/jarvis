package devices

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A slow projection of a full list shares a connection with the first page
// and the watch. Only the watch receipt depends on the preceding replay.
func TestOpenChatsWhileProjectingSessions(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d := newTestDevices(t)
		m := newMachine(d, MachineConfig{ID: "box", Kind: "ssh"})
		d.addEntry(m)
		started, release := make(chan struct{}), make(chan struct{})
		resume := sync.OnceFunc(func() { close(release) })
		defer resume()
		var events []string
		d.opts.Event = func(_, event string, _ json.RawMessage) bool {
			if event == "sessions.changed" {
				close(started)
				<-release
			}
			events = append(events, event)
			return false
		}

		client, server := net.Pipe()
		defer server.Close()
		node := rpc.New("node", server)
		node.EnableLanes(nodeproto.ControlLane, nodeproto.BulkLane)
		tails := map[string]int{"running": 2, "idle": 4, "older": 20000}
		node.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
			switch method {
			case "node.info":
				return proto.NodeInfo{Protocol: nodeproto.Version, Capabilities: nodeproto.Announced}, nil
			case "session.items":
				var p struct {
					ID string `json:"session_id"`
				}
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				end := tails[p.ID]
				items := []proto.Item{
					{ID: p.ID + "-user", Seq: end - 1, Role: "user", Kind: proto.KindText, Text: "Question"},
					{ID: p.ID + "-answer", Seq: end, Role: "assistant", Kind: proto.KindText, Text: "Answer"},
				}
				return map[string]any{"items": items, "history": p.ID, "to_seq": end, "from_seq": end - 2, "has_more": end > 2}, nil
			case "session.watch":
				return nil, node.Notify("session.items", json.RawMessage(`{"session_id":"running","items":[],"to_seq":2}`))
			}
			return nil, &rpc.Error{Code: "unsupported"}
		}
		go node.Serve(t.Context(), server)
		m.dialNode = func(context.Context) (net.Conn, error) { return client, nil }
		conn, err := m.establish(t.Context(), cfgPath(m))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.close()
		m.mu.Lock()
		m.peer, m.online, m.info = conn.peer, true, conn.info
		m.mu.Unlock()

		list := []proto.Session{
			{SessionID: "running", Status: proto.StatusWorking},
			{SessionID: "idle", Status: proto.StatusIdle},
			{SessionID: "older", Status: proto.StatusDone},
		}
		if err := node.Notify("sessions.changed", map[string]any{"sessions": list}); err != nil {
			t.Fatal(err)
		}
		<-started
		watching := make(chan error, 1)
		go func() {
			watching <- conn.peer.Call(t.Context(), "session.watch", map[string]any{"session_id": "running"}, nil)
		}()
		synctest.Wait()
		pages := make(chan string, len(list))
		for _, row := range m.sessionList() {
			go func() {
				id := row.SessionID
				params, _ := json.Marshal(map[string]any{"session_id": id, "turns": 6, "visible_exchanges": true, "fold_work": true, "lazy_images": true})
				raw, err := d.Call(t.Context(), devicewire.NodeCall{MachineID: "box", Method: "session.items", Params: params})
				var page struct {
					History string
					Items   []proto.Item
				}
				if err != nil || json.Unmarshal(raw, &page) != nil || page.History != id || len(page.Items) != 2 ||
					page.Items[0].ID != id+"-user" || page.Items[1].ID != id+"-answer" || page.Items[1].Seq != tails[id] {
					t.Errorf("wrong history for %s: %v", id, err)
					return
				}
				pages <- id
			}()
		}
		synctest.Wait()
		if len(pages) != len(list) || len(events) != 0 || len(watching) != 0 {
			t.Errorf("before release: %d pages, events %v, %d watch replies", len(pages), events, len(watching))
		}
		resume()
		synctest.Wait()
		if err := <-watching; err != nil || !slices.Equal(events, []string{"sessions.changed", "session.items"}) {
			t.Fatalf("after release: events %v, watch error %v", events, err)
		}
	})
}
