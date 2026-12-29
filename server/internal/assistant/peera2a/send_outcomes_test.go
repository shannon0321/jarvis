package peera2a

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// sendAndRead makes one a2a_send and reads it as a conversation shows it: its answer, or its refusal as the tool's
// error result, projected from the call. saved is the same answer as it was saved before it said delivery.
func sendAndRead(t *testing.T, f *fixture, args string) (now, saved *proto.CollaborationFacet, task string) {
	t.Helper()
	out, err := f.d.PeerSend(context.Background(), "box", "s1", "todo_1", false, json.RawMessage(args))
	call := turnmodel.CollaborationCall(&proto.Item{ToolName: "mcp__persona__a2a_send", ToolInput: json.RawMessage(args)})
	if call == nil {
		t.Fatalf("%s is no send", args)
	}
	if err != nil {
		return turnmodel.CollaborationResult(*call, &proto.Item{Text: err.Error(), IsError: true}), nil, ""
	}
	raw, _ := json.Marshal(out)
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	task, _ = fields["task_id"].(string)
	now = turnmodel.CollaborationResult(*call, &proto.Item{Text: string(raw)})
	// The answer says it itself: an older computer reads delivery, not the task's state.
	if fields["delivery"] != now.Status {
		t.Errorf("%s: delivery %v, read %s", args, fields["delivery"], now.Status)
	}
	delete(fields, "delivery")
	delete(fields, "title")
	before, _ := json.Marshal(fields)
	return now, turnmodel.CollaborationResult(*call, &proto.Item{Text: string(before)}), task
}

// reads holds both readings to want; title is the Agent an answer names.
func reads(t *testing.T, now, saved *proto.CollaborationFacet, want, title string) {
	t.Helper()
	for form, got := range map[string]*proto.CollaborationFacet{"answer": now, "saved answer": saved} {
		if got != nil && got.Status != want {
			t.Errorf("the %s reads %s, want %s: %+v", form, got.Status, want, got)
		}
	}
	if now.Title != title {
		t.Errorf("the send names %q, want %q", now.Title, title)
	}
}

func TestAnExternalSendReadsAsWhatBecameOfIt(t *testing.T) {
	t.Parallel()
	const hello = `{"session_id":"peer:helper","text":"Remind them"}`
	for name, c := range map[string]struct {
		answer answerSpec
		want   string
	}{
		"taken":           {answerSpec{202, `{"protocol":"persona.a2a.v1","state":"accepted"}`}, "delivered"},
		"done at once":    {answerSpec{200, `{"protocol":"persona.a2a.v1","state":"completed","summary":"Sent."}`}, "delivered"},
		"asks for more":   {answerSpec{200, `{"protocol":"persona.a2a.v1","state":"needs_input","summary":"Which one?"}`}, "delivered"},
		"refused by it":   {answerSpec{403, `{"error":"no"}`}, "failed"},
		"not reached yet": {answerSpec{503, ``}, "waiting"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.peer(t, "helper", newPeerServer(t, c.answer).URL, nil)
			now, saved, _ := sendAndRead(t, f, hello)
			reads(t, now, saved, c.want, "Helper helper")
			// A refusal says what the Agent answered, not the answer's JSON.
			if c.want == "failed" && (!strings.Contains(now.Error, "refused the task: HTTP 403") || strings.Contains(now.Error, `"state"`)) {
				t.Errorf("error %q", now.Error)
			}
			// Asked again, the same text is not sent again and reads the same.
			again, saved, _ := sendAndRead(t, f, hello)
			reads(t, again, saved, c.want, "Helper helper")
		})
	}
}

func TestAnExternalSendThatNeverLeftReadsAsFailed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	peer := newPeerServer(t, answerSpec{202, `{}`})
	f.peer(t, "helper", peer.URL, nil)
	off := false
	f.peer(t, "resting", peer.URL, func(r *PeerRequest) { r.Enabled = &off })

	// The red line refuses it: the answer is stored, not an error.
	now, saved, _ := sendAndRead(t, f, `{"session_id":"peer:helper","text":"Use password: hunter2hunter2 to log in"}`)
	reads(t, now, saved, "failed", "Helper helper")
	for name, args := range map[string]string{
		"an unknown Agent":      `{"session_id":"peer:nobody","text":"x"}`,
		"a disabled Agent":      `{"session_id":"peer:resting","text":"x"}`,
		"a task there is not":   `{"session_id":"xa2a_000000000000","text":"x"}`,
		"a cancel with no task": `{"session_id":"peer:helper","text":"x","cancel":true}`,
	} {
		now, saved, _ := sendAndRead(t, f, args)
		if saved != nil || now.Status != "failed" || now.Error == "" {
			t.Errorf("%s: %+v", name, now)
		}
	}
	if len(peer.seen()) != 0 {
		t.Fatalf("%d left all the same", len(peer.seen()))
	}
}

// A card the owner has yet to approve again refuses a send until they do.
func TestASendAwaitingTheOwnersApprovalReadsAsFailed(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	a.set("securitySchemes", map[string]any{})
	a.set("securityRequirements", []any{})
	f := v1Fixture(t, a)
	f.standardPeer(t, "desk", a, nil)
	if err := f.st.PeerA2ATransaction(context.Background(), func(tx *managerstore.PeerA2ATx) error {
		p, _, err := tx.Peer("desk")
		if err != nil {
			return err
		}
		p.ReviewState = ReviewPending
		_, err = tx.ReplacePeer(p)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	now, _, _ := sendAndRead(t, f, `{"session_id":"peer:desk","text":"Find the papers"}`)
	if now.Status != "failed" || !strings.Contains(now.Error, "approve") {
		t.Fatalf("%+v", now)
	}
}

func TestAWithdrawalAndAReplyReadAsWhatTheyDid(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	peer := newPeerServer(t, answerSpec{202, `{"protocol":"persona.a2a.v1","state":"accepted"}`})
	f.peer(t, "helper", peer.URL, nil)
	const hello = `{"session_id":"peer:helper","text":"Remind them"}`
	_, _, task := sendAndRead(t, f, hello)

	cancel := `{"session_id":"` + task + `","text":"not needed","cancel":true}`
	now, saved, _ := sendAndRead(t, f, cancel)
	reads(t, now, saved, "delivered", "Helper helper")
	// The withdrawn task, asked for again, was not sent.
	now, saved, _ = sendAndRead(t, f, hello)
	reads(t, now, saved, "failed", "Helper helper")
	// A task that has ended cannot be withdrawn or answered.
	for _, args := range []string{cancel, `{"session_id":"` + task + `","text":"Here"}`} {
		if now, _, _ := sendAndRead(t, f, args); now.Status != "failed" {
			t.Errorf("%s: %+v", args, now)
		}
	}
	if len(peer.seen()) != 1 {
		t.Fatalf("%d posts", len(peer.seen()))
	}
}

// An Agent that pulls its work takes a send when it asks next, and a reply to its question likewise.
func TestASendToAPullingAgentWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	name := "Lab box"
	if _, err := f.d.CreatePeer(context.Background(), PeerRequest{ID: "lab", Name: &name, Binding: "reverse-pull-lease"}); err != nil {
		t.Fatal(err)
	}
	now, saved, task := sendAndRead(t, f, `{"session_id":"peer:lab","text":"Run the benchmark"}`)
	reads(t, now, saved, "waiting", "Lab box")
	if err := f.st.PeerA2ATransaction(context.Background(), func(tx *managerstore.PeerA2ATx) error {
		r, _, err := tx.Task(task)
		if err != nil {
			return err
		}
		r.State = StateNeedsInput
		return tx.UpdateTask(r)
	}); err != nil {
		t.Fatal(err)
	}
	now, saved, _ = sendAndRead(t, f, `{"session_id":"`+task+`","text":"Use the 2026 set"}`)
	reads(t, now, saved, "waiting", "Lab box")
}
