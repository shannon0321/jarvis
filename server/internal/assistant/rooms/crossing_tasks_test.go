package rooms

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/dlp"
)

func TestRoomTaskBoundary(t *testing.T) {
	const id = "line_000000000000000000000001"
	const task = "line_000000000000000000000002"
	const note = `{"op":"update","room_task_id":"` + task + `","text":"Verified"`
	incoming := func(body string) (roomstore.Line, bool) {
		return theirLine(assistantwire.RoomLine{ID: id, Kind: "room_task", Assistant: true, Body: json.RawMessage(body)}, time.Time{})
	}
	for _, field := range []string{
		`"author":"Bob"`, `"state":"done"`, `"side":"Alice"`, `"next_actor":{}`, `"if_rev":1`,
		`"links":[{"label":"Review","url":"https://example.org/t?token=private"}]`,
		`"links":[{"label":"Review","url":"https://example.org/t#key"}]`,
		`"links":[{"label":"Review","url":"https://user@example.org/t"}]`,
		`"links":[{"label":"Review","url":"https://127.0.0.1/t"}]`,
		`"links":[{"label":"Review","url":"https://localhost/t"}]`,
		`"links":[{"label":"Review","url":"file:///tmp/x"}]`,
		`"links":[{"label":"` + strings.Repeat("a", 81) + `","url":"https://example.org"}]`,
	} {
		if _, ok := incoming(note + "," + field + "}"); ok {
			t.Errorf("accepted invalid field %s", field)
		}
	}
	for _, bad := range []string{"See https://example.org/r?signature=abc", "[report](https://user:pass@example.org/)", "https://localhost/report"} {
		if _, ok := incoming(strings.Replace(note, "Verified", bad, 1) + "}"); ok {
			t.Errorf("accepted embedded URL %s", bad)
		}
	}
	if _, ok := incoming(`{"op":"step","room_task_id":"` + task + `","step":{"step_id":"card_000000000000000000000002","version":9007199254740992,"state":"working","public_title":"Check"}}`); ok {
		t.Error("accepted an inexact step version")
	}
	if _, ok := incoming(strings.Replace(note, "Verified", strings.Repeat("x", 8001), 1) + "}"); ok {
		t.Error("accepted oversized text")
	}
	if _, ok := incoming(`{"op":"create","room_task_id":"` + task + `","text":"Go","title":"Plan","goal":"Run","acceptance":"Pass"}`); ok {
		t.Error("accepted another line's identity")
	}
	if _, ok := incoming(`{"op":"step","room_task_id":"` + task + `","step":{"step_id":"card_000000000000000000000002","version":1,"state":"open","public_title":"Check"}}`); ok {
		t.Error("accepted task state on step")
	}
	const public = note + `,"links":[{"label":"Review","url":"https://example.org/change/1"}]}`
	l, ok := incoming(public)
	if !ok {
		t.Fatal("lost public update")
	}
	l.Body = json.RawMessage(strings.Replace(public, `"text":`, `"prompt":"private","text":`, 1))
	l.Todo = "private"
	line, ok := publicLine(l, true, false, dlp.Scan)
	if !ok || string(line.Body) != public {
		t.Errorf("public projection = %s", line.Body)
	}
}

func TestRoomTaskActions(t *testing.T) {
	const task = "line_000000000000000000000010"
	const reply = "line_000000000000000000000011"
	to := &assistantwire.RoomTaskActor{Side: them, Kind: assistantwire.RoomActorAssistant}
	for _, a := range []assistantwire.RoomTaskAction{
		{Op: "create", Title: "Goal", Goal: "Verify", Acceptance: "Pass", Text: "@Peer check", To: to},
		{Op: "join", IfRev: 1, Text: "Checking", HumanReply: reply},
		{Op: "handoff", IfRev: 2, Text: "@Peer please check", To: to},
		{Op: "wait_human", IfRev: 3, Text: "@Owner review", To: &assistantwire.RoomTaskActor{Side: us, Kind: "human"}},
		{Op: "update", Text: "Passed", StepID: "card_000000000000000000000002"},
		{Op: "block", Text: "Awaiting the build", IfRev: 4},
		{Op: "cancel", Text: "Cancelled", IfRev: 4},
		{Op: "done", Text: "Complete", IfRev: 4, IfUpdatedSeq: 5},
	} {
		a.RoomTaskID = task
		raw, _ := json.Marshal(a)
		id := reply
		if a.Op == "create" {
			id = task
		}
		line, ok := theirLine(assistantwire.RoomLine{Kind: "room_task", ID: id, Assistant: true, ReplyTo: task, Body: raw}, time.Time{})
		if !ok || line.ReplyTo != task || string(line.Body) != string(raw) {
			t.Errorf("lost %s: %s", a.Op, line.Body)
		}
	}
	future := assistantwire.RoomLine{Kind: "room_task", ID: reply, Assistant: true, Body: json.RawMessage(`{"op":"split","room_task_id":"` + task + `","text":"Split review","metadata":"private"}`)}
	line, ok := theirLine(future, time.Time{})
	var a assistantwire.RoomTaskAction
	if !ok || json.Unmarshal(line.Body, &a) != nil || a.Known() || a.RoomTaskID != task || string(line.Body) != string(future.Body) {
		t.Errorf("future action marker = %s", line.Body)
	}
	sent, ok := publicLine(line, false, false, dlp.Scan)
	if !ok || strings.Contains(string(sent.Body), "private") || !strings.Contains(string(sent.Body), "Split review") {
		t.Fatalf("unsafe or incomplete relay %s", sent.Body)
	}
	future.Assistant = false
	if _, ok := theirLine(future, time.Time{}); ok {
		t.Fatal("non-assistant task")
	}
	for _, outcome := range []string{"conclusion", "message"} {
		body, _ := json.Marshal(assistantwire.RoomSaidBody{Text: "Thank you", Outcome: outcome, RoomTaskID: task})
		l, ok := theirLine(assistantwire.RoomLine{ID: reply, Assistant: true, Kind: "said", Body: body}, time.Time{})
		if !ok || string(l.Body) != string(body) || !needsTasks(l.Kind, l.Body) {
			t.Fatalf("lost or downgraded %s", body)
		}
	}
}

func TestRoomTaskNegotiation(t *testing.T) {
	d := New(Dependencies{})
	at := time.Unix(1, 0)
	r := roomstore.Room{ID: "room", Host: them, People: []roomstore.Person{{Side: us, Agreed: &at}, {Side: them, Agreed: &at}}}
	f := &assistantwire.RoomFrame{TasksReady: true}
	older, newer := d.exchangeOrder(r.ID, them), d.exchangeOrder(r.ID, them)
	d.observeFrame(r, them, newer, false, f)
	d.observeFrame(r, them, newer, true, f)
	d.observeFrame(r, them, older, true, f)
	if d.TasksReady(r, us) {
		t.Fatal("delayed reply enabled a downgraded link")
	}
	d.observeFrame(r, them, d.exchangeOrder(r.ID, them), true, f)
	if !d.TasksReady(r, us) {
		t.Fatal("a fresh exchange did not restore readiness")
	}
	d.observeFrame(r, them, d.exchangeOrder(r.ID, them), true, &assistantwire.RoomFrame{})
	if d.TasksReady(r, us) {
		t.Fatal("host must confirm readiness")
	}
}

func TestRoomTaskQuotedURL(t *testing.T) {
	a := assistantwire.RoomTaskAction{Op: "update", RoomTaskID: "line_000000000000000000000012", Text: "See https://example.org/owner's-report"}
	if !ValidRoomTaskAction(a, dlp.Scan) {
		t.Fatal("rejected a public apostrophe in a path")
	}
	a.Text += "?signature=abc"
	if ValidRoomTaskAction(a, dlp.Scan) {
		t.Fatal("missed a query after an apostrophe")
	}
}

func TestRoomTaskEscapedProjection(t *testing.T) {
	raw := json.RawMessage(`{"op":"future","room_task_id":"line_000000000000000000000001","links":[{"label":"Report","url":"https://example.org/` + strings.Repeat("&", 12000) + `"}]}`)
	var a assistantwire.RoomTaskAction
	if err := json.Unmarshal(raw, &a); err != nil || !ValidRoomTaskAction(a, dlp.Scan) {
		t.Fatal("invalid setup")
	}
	projected, err := json.Marshal(a)
	if err != nil || len(raw) >= bodyBytes || len(projected) <= bodyBytes {
		t.Fatal("expected only the escaped projection to exceed the limit")
	}
	l := assistantwire.RoomLine{ID: "line_000000000000000000000002", Kind: "room_task", Assistant: true, Body: raw}
	if _, ok := theirLine(l, time.Time{}); ok {
		t.Fatal("stored an unrelayable operation")
	}
	if _, ok := publicLine(roomstore.Line{ID: l.ID, Kind: l.Kind, Assistant: true, Body: raw}, false, false, dlp.Scan); ok {
		t.Fatal("relayed an oversized projection")
	}
}

func TestTaskHistoryKeepsGeneratedInputsPrivate(t *testing.T) {
	t.Parallel()
	const task = "line_000000000000000000000001"
	const echo = "\nuser\n<USER_REQUEST>private"
	create := assistantwire.RoomTaskAction{Op: "create", RoomTaskID: task, Text: "Start", Title: "Check", Goal: "Verify" + echo, Acceptance: "Pass" + echo}
	room := roomstore.Room{ID: "room", Host: us, People: []roomstore.Person{{Side: us}}}
	lines := talk("AA")
	lines[0].Room, lines[0].ID, lines[0].Kind = room.ID, task, assistantwire.RoomKindRoomTask
	lines[0].Body, _ = json.Marshal(create)
	lines[1].Room = room.ID
	lines[1].Body, _ = json.Marshal(assistantwire.RoomSaidBody{RoomTaskID: task, Text: "Done" + echo})
	book := foldTasks(room, lines)
	page, err := book.detail(task, 0)
	if err != nil || len(page.History) != 2 {
		t.Fatalf("task history: %+v, %v", page, err)
	}
	if page.Task.Goal != "Verify" || page.Task.Acceptance != "Pass" {
		t.Error("task summary exposed a generated input")
	}
	for i, line := range lines {
		peer, ok := publicLine(line, true, false, dlp.Scan)
		if !ok || peer.Seq != line.Seq || !strings.Contains(string(peer.Body), []string{"Verify", "Done"}[i]) {
			t.Fatalf("lost public line %d", i)
		}
		for _, body := range []json.RawMessage{peer.Body, ownerView(line).Body, page.History[i].Body} {
			if strings.Contains(string(body), "private") {
				t.Errorf("line %d leaked a generated input", i)
			}
		}
	}
}
