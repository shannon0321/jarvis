package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The transport fake uses real database receipts; hub/send_process_test.go tests
// the production sendOnce transport separately. Every phase is a new OS process.
type retryProcessHub struct {
	*fakeHub
	database *db.DB
	effects  string
	crash    bool
	outcome  string
}

func (h *retryProcessHub) claimSend(ctx context.Context, id, machine, session string) (string, error) {
	tag, err := h.database.Exec(ctx, `INSERT INTO sent_messages (client_msg_id, machine_id, session_id, state)
		VALUES ($1, $2, $3, 'sending') ON CONFLICT DO NOTHING`, id, machine, session)
	if err != nil || tag.RowsAffected() == 1 {
		return "", err
	}
	var state string
	err = h.database.QueryRow(ctx, `SELECT state FROM sent_messages WHERE client_msg_id = $1`, id).Scan(&state)
	if errors.Is(err, db.ErrNoRows) {
		return h.claimSend(ctx, id, machine, session)
	}
	return state, err
}

func (h *retryProcessHub) settleSend(ctx context.Context, id, state string) error {
	if state == "" {
		_, err := h.database.Exec(ctx, `DELETE FROM sent_messages WHERE client_msg_id = $1`, id)
		return err
	}
	_, err := h.database.Exec(ctx, `UPDATE sent_messages SET state = $2 WHERE client_msg_id = $1`, id, state)
	return err
}

func (h *retryProcessHub) DeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, error) {
	if p.Method != DeviceSessionSendOnce {
		return h.fakeHub.DeviceCall(ctx, p)
	}
	var a map[string]any
	if err := json.Unmarshal(p.Params, &a); err != nil {
		return nil, err
	}
	id, _ := a["client_msg_id"].(string)
	state, err := h.claimSend(ctx, id, "box", "s1")
	if err != nil {
		return nil, err
	}
	if state == "delivered" {
		return json.RawMessage(`{}`), nil
	}
	if state != "" {
		return nil, errors.New("delivery unknown")
	}
	f, err := os.OpenFile(h.effects, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString(id + "\n")
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	if h.crash && h.outcome == "sending" {
		os.Exit(23)
	}
	state = "delivered"
	if h.outcome == "unknown" {
		state = "unknown"
	}
	if err := h.settleSend(ctx, id, state); err != nil {
		return nil, err
	}
	if h.crash {
		os.Exit(23)
	} // accepted, before manager acknowledgement
	return json.RawMessage(`{}`), nil
}

func TestModelRetryProcessHelper(t *testing.T) {
	phase := os.Getenv("PERSONA_RETRY_PHASE")
	if phase == "" {
		t.Skip("subprocess helper")
	}
	ctx := context.Background()
	database, err := db.Open(ctx, os.Getenv(dbtest.Env), db.AllSets)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	f := newFakeHub()
	hub := &retryProcessHub{fakeHub: f, database: database, effects: os.Getenv("PERSONA_RETRY_EFFECTS"), crash: phase == "seed-crash", outcome: os.Getenv("PERSONA_RETRY_OUTCOME")}
	s := newServiceOn(t, f, managerstore.New(database))
	s.hub = hub
	s.work.switches = &TriageSwitches{}
	c := apiErrorTurn("s1", "503 Service Unavailable")
	c.Assistant = os.Getenv("PERSONA_RETRY_MAIN") == "assistant"
	ns, err := strconv.ParseInt(os.Getenv("PERSONA_RETRY_TURN"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	c.UpdatedAt = time.Unix(0, ns).UTC()
	f.setSessions("box", c)
	if phase == "seed" || phase == "seed-crash" {
		triage(t, s, "s1")
		if phase == "seed" {
			return
		}
	} else if !s.loadWork(ctx) {
		t.Fatal("pending work not loaded")
	}
	e := entryOf(t, s, "s1")
	if phase == "stop" {
		// A new failure schedules another retry; Stop must persist its retirement.
		e.WakeAt = ptrRetryTime(time.Now())
		e.Work.WakeAt = e.WakeAt
		s.putWork(ctx, e)
		s.UserStopped(ctx, SessionRef{MachineID: "box", SessionID: "s1"})
	} else {
		var wg sync.WaitGroup
		for range 10 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.workWake(ctx, s.newWorkView(ctx), [2]string{"box", "s1"}, time.Now().Add(time.Hour))
			}()
		}
		wg.Wait()
	}
	b, err := os.ReadFile(hub.effects)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ch := range b {
		if ch == '\n' {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("side effects=%d: %s", n, b)
	}
	got := entryOf(t, s, "s1")
	uncertain := hub.outcome == "unknown" || hub.outcome == "sending"
	if phase == "recover" && uncertain {
		if got.WakeAt == nil {
			t.Fatal("uncertain send lost pending retry")
		}
		return
	}
	if got.WakeAt != nil {
		t.Fatalf("retry remains pending after %s: %+v", phase, got)
	}
	if phase == "cancelled" && got.Work.RetiredAt == nil {
		t.Fatal("Stop lost on restart")
	}
}

func ptrRetryTime(at time.Time) *time.Time { return &at }
