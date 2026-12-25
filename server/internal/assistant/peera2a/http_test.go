package peera2a

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func (f *fixture) mux() *http.ServeMux {
	mux := http.NewServeMux()
	f.d.RegisterRoutes(func(p string, h http.HandlerFunc) { mux.HandleFunc(p, h) })
	return mux
}

func call(mux *http.ServeMux, method, path, body, role string, scopes ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if role != "" {
		req.Header.Set(assistantwire.RoleHeader, role)
	}
	for _, s := range scopes {
		req.Header.Add(assistantwire.ScopesHeader, s)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestTheOwnerManagesPeersAndReadsTasksOverHTTP(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	peer := newPeerServer(t, answerSpec{202, `{"protocol":"persona.a2a.v1","state":"accepted"}`})
	mux := f.mux()
	rec := call(mux, "POST", "/api/v1/a2a/peers", `{"id":"helper","name":"Helper","endpoint_url":"`+peer.URL+`","auth_token":"tok-123456"}`, "")
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "tok-123456") || !strings.Contains(rec.Body.String(), `"has_auth_token":true`) {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if rec := call(mux, "POST", "/api/v1/a2a/peers", `{"id":"helper","endpoint_url":"`+peer.URL+`"}`, ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), CodePeerExists) {
		t.Fatalf("a second create: %d %s", rec.Code, rec.Body)
	}
	if rec := call(mux, "PUT", "/api/v1/a2a/peers/helper", `{"description":"Posts for me"}`, "full"); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "Posts for me") {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	task := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Go"}).Task
	var list struct{ Tasks []Task }
	rec = call(mux, "GET", "/api/v1/a2a/tasks?state=accepted&peer_id=helper", "", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Tasks) != 1 || list.Tasks[0].ID != task.ID {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := call(mux, "GET", "/api/v1/a2a/tasks?state=lost", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown state: %d", rec.Code)
	}
	if rec := call(mux, "GET", "/api/v1/a2a/tasks/"+task.ID, "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"events"`) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	for _, c := range []struct{ method, path string }{{"GET", "/api/v1/a2a/peers"}, {"GET", "/api/v1/a2a/tasks"},
		{"DELETE", "/api/v1/a2a/peers/helper"}, {"POST", "/api/v1/a2a/tasks/" + task.ID + "/cancel"}} {
		if rec := call(mux, c.method, c.path, "", "scoped", "a2a.callback"); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as a scoped device: %d", c.method, c.path, rec.Code)
		}
	}
	if rec := call(mux, "POST", "/api/v1/a2a/tasks/"+task.ID+"/cancel", "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cancelled"`) {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	if rec := call(mux, "DELETE", "/api/v1/a2a/peers/helper", "", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
}

func TestOnlyACallbackCredentialReportsOnATask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	peer := newPeerServer(t, answerSpec{202, `{}`})
	f.peer(t, "helper", peer.URL, nil)
	task := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Go"}).Task
	mux := f.mux()
	path := "/api/v1/a2a/callbacks/" + task.ID
	body := `{"protocol":"persona.a2a.v1","task_id":"` + task.ID + `","idempotency_key":"evt-1","state":"completed","summary":"Done","output":{"n":1},"error":""}`
	for _, c := range []struct {
		role   string
		scopes []string
	}{{"scoped", []string{"inbox.ingest"}}, {"extension", []string{"a2a.callback"}}, {"guest", nil}} {
		if rec := call(mux, "POST", path, body, c.role, c.scopes...); rec.Code != http.StatusForbidden {
			t.Errorf("%s %v: %d", c.role, c.scopes, rec.Code)
		}
	}
	rec := call(mux, "POST", path, body, "scoped", "inbox.ingest", "a2a.callback")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"completed"`) || !strings.Contains(rec.Body.String(), `"duplicate":false`) {
		t.Fatalf("callback: %d %s", rec.Code, rec.Body)
	}
	if rec := call(mux, "POST", path, body, "scoped", "a2a.callback"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicate":true`) {
		t.Fatalf("the same callback: %d %s", rec.Code, rec.Body)
	}
	if rec := call(mux, "POST", path, strings.Replace(body, "evt-1", "evt-2", 1), "scoped", "a2a.callback"); rec.Code != http.StatusConflict {
		t.Fatalf("a callback after the end: %d %s", rec.Code, rec.Body)
	}
	if rec := call(mux, "POST", path, `{"protocol":"nope"}`, "scoped", "a2a.callback"); rec.Code != http.StatusBadRequest {
		t.Fatalf("another protocol: %d", rec.Code)
	}
}

func TestTheA2AToolsSeePeersBesideSessions(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	peer := newPeerServer(t, answerSpec{202, `{"protocol":"persona.a2a.v1","state":"accepted","external_task_id":"e1"}`})
	f.peer(t, "helper", peer.URL, nil)
	off := false
	f.peer(t, "resting", peer.URL, func(r *PeerRequest) { r.Enabled = &off })
	list, err := f.d.PeerSessions(ctx)
	raw, _ := json.Marshal(list)
	if err != nil || len(list) != 1 || !strings.Contains(string(raw), `"kind":"external","session_id":"peer:helper"`) ||
		!strings.Contains(string(raw), `"skills":2`) || len(raw) > l0Bytes+2 {
		t.Fatalf("sessions: %s %v", raw, err)
	}
	out, err := f.d.PeerSend(ctx, "box", "s1", "todo_3", false, json.RawMessage(`{"session_id":"peer:helper","text":"Remind them",
		"intent":"remind_review","input":{"pr":7}}`))
	raw, _ = json.Marshal(out)
	if err != nil || !strings.Contains(string(raw), `"state":"accepted"`) || !strings.Contains(string(raw), `"callback_ref":{"kind":"todo","id":"todo_3"}`) ||
		!strings.Contains(string(raw), "you will be told") {
		t.Fatalf("send: %s %v", raw, err)
	}
	var sentOut struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(raw, &sentOut)
	again, _ := f.d.PeerSend(ctx, "box", "s1", "todo_3", false, json.RawMessage(`{"session_id":"peer:helper","text":"Remind them",
		"intent":"remind_review","input":{"pr":7}}`))
	if raw, _ := json.Marshal(again); !strings.Contains(string(raw), "not sent again") || len(peer.seen()) != 1 {
		t.Fatalf("send again: %s, %d posts", raw, len(peer.seen()))
	}
	task, err := f.d.PeerRead(ctx, sentOut.TaskID)
	if text, _ := task.(string); err != nil || !strings.Contains(text, `"task_id":"`+sentOut.TaskID+`"`) ||
		!strings.Contains(text, `"state":"accepted"`) || len(text) > taskBytes {
		t.Fatalf("read the task: %v %v", task, err)
	}
	p, err := f.d.PeerRead(ctx, "peer:helper")
	if text, _ := p.(string); err != nil || !strings.Contains(text, sentOut.TaskID) || !strings.Contains(text, `"kind":"external"`) ||
		!strings.Contains(text, `<external-agent-card trust="untrusted" peer="helper">`) {
		t.Fatalf("read the peer: %v %v", p, err)
	}
	for _, args := range []string{`{"session_id":"helper","text":"x"}`, `{"session_id":"peer:helper","text":"x","bogus":1}`,
		`{"session_id":"peer:nobody","text":"x"}`, `{"session_id":"peer:helper","text":""}`, `{"session_id":"peer:helper","text":"x","intent":"delete_all"}`} {
		if _, err := f.d.PeerSend(ctx, "box", "s1", "", true, json.RawMessage(args)); err == nil {
			t.Errorf("%s was delegated", args)
		}
	}
	if _, err := f.d.PeerRead(ctx, "peer:nobody"); err == nil {
		t.Error("an unknown peer was read")
	}
}
