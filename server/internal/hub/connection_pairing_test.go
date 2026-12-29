package hub

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Exercise both stores and the real relay. Only the runtime and its native transcript are simulated.
func TestMainPairsAnExistingLeaseThroughHub(t *testing.T) { pairLeaseThroughHub(t, false) }
func TestMainPairsANewLeaseThroughHub(t *testing.T)       { pairLeaseThroughHub(t, true) }

func pairLeaseThroughHub(t *testing.T, fresh bool) {
	ctx := context.Background()
	h := newTestHub(t)
	st, err := hubstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	h.store = st
	h.public.id = "issuer"
	useManagerDB(t, h, dbtest.Path(t))
	mgr := managerDB(t, h)
	n := newAssistantNode(t, h)
	n.m.info.Home = "/home/me"
	const session = "main-0001"
	if err := mgr.PutSetting(ctx, "assistant", assistant.Settings{MachineID: "server", Main: session, Timezone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	editSessions(n.m, func([]proto.Session) []proto.Session {
		return []proto.Session{{SessionID: session, Assistant: true, SourceInstanceID: "instance", Cwd: convDir, Status: proto.StatusIdle, UpdatedAt: time.Now()}}
	})
	n.known[session] = true
	owner, grant := rand.Text(), rand.Text()
	if err := st.CreateDeviceToken(ctx, hubstore.DeviceToken{ID: "web", Role: "full", Kind: "web", Name: "Web"}, hashToken(owner)); err != nil {
		t.Fatal(err)
	}
	if !fresh {
		if err := st.CreateDeviceToken(ctx, hubstore.DeviceToken{ID: "grant", Role: "scoped", Kind: "other", Name: "Docs", Scopes: []string{"a2a.lease:docs"}}, hashToken(grant)); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(h.routes())
	t.Cleanup(srv.Close)
	a := dialAssistant(t, h, srv.URL, true)
	mux := srv.Config.Handler
	do := func(path, credential, body string, capability bool, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Header.Set("Content-Type", "application/json")
		if capability {
			req.Header.Set(proto.ConnectionHeader, proto.FeatureConnectionApproval)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s status %d want %d", path, w.Code, want)
		}
		return w.Body.String()
	}
	const pull = "a2a/lease/docs/pull"
	if body := do(pull, owner, "{}", false, 404); !strings.Contains(body, "a2a_peer_unknown") {
		t.Fatal("unexpected 404")
	}
	if !fresh {
		if body := do(pull, grant, "{}", false, 404); !strings.Contains(body, "a2a_peer_unknown") {
			t.Fatal("unexpected lease 404")
		}
	}
	ref := assistantwire.SessionRef{MachineID: "server", SessionID: session}
	if err := h.callBus(ctx, "assistant", assistantwire.MethodOwnerInput, assistantwire.UserSpokeParams{SessionRef: ref, Text: "Connect Docs", ClientMsgID: "input"}, nil); err != nil {
		t.Fatal(err)
	}
	a.svc.TurnStarted(ctx, ref)
	args := json.RawMessage(`{"key":"connections.a2a","action":"add","value":{"id":"docs","name":"Docs","binding":"reverse-pull-lease","credential_ref":"existing-match","trust_zone":"paired"}}`)
	n.mu.Lock()
	n.items = []proto.Item{{Role: "user", Kind: proto.KindText, Text: "Connect Docs", ClientMsgID: "input"}, {Role: "assistant", Kind: proto.KindToolUse, ToolUseID: "use", ToolName: "persona_settings", ToolInput: args}}
	n.mu.Unlock()
	request := func(sid string, assistant bool, proof proto.SourcePermission) proto.ToolResult {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"name": "persona_settings", "args": args, "session_id": sid, "assistant": assistant, "source_permission": proof})
		out, handled, err := a.svc.NodeRequest(ctx, "server", "mcp.call", raw)
		if err != nil || !handled {
			t.Fatalf("MCP %v: %v", handled, err)
		}
		return out.(proto.ToolResult)
	}
	proof := proto.SourcePermission{At: time.Now(), Session: session, Generation: "1", Class: "prompting", Digest: proto.SourceCallDigest("persona_settings", args)}
	stale := proof
	stale.At = proof.At.Add(-time.Hour)
	if !request(session, true, stale).IsError || !request(session, true, proto.SourcePermission{}).IsError || !request("worker", false, proof).IsError {
		t.Fatal("unproven caller admitted")
	}
	res := request(session, true, proof)
	var pending struct {
		ID string `json:"interaction_id"`
	}
	if res.IsError || json.Unmarshal([]byte(textOf(res)), &pending) != nil || pending.ID == "" {
		t.Fatalf("proposal: %s", textOf(res))
	}
	var ix proto.Interaction
	eventually(t, time.Second, "connection on bus", func() bool { var found bool; ix, found = h.pendingInteraction(pending.ID); return found })
	expected := "existing"
	if fresh {
		expected = "new"
	}
	if ix.Connection == nil || ix.Connection.Credential != expected {
		t.Fatal("no pinned grant")
	}
	resolve := "interactions/" + ix.ID + "/resolve"
	decision := `{"allow":true,"action":"` + ix.Connection.Digest + `"}`
	do(resolve, owner, decision, false, 403)
	do(resolve, owner, decision, true, 200)
	if peers, err := mgr.A2APeers(ctx); err != nil || len(peers) != 1 {
		t.Fatal("registration", err, len(peers))
	}
	grantID := "grant"
	if fresh {
		tokens, err := st.DeviceTokens(ctx)
		if err != nil || len(tokens) != 1 {
			t.Fatal("manager issued a credential")
		}
		do(pull, owner, "{}", false, 409)
		var issued struct {
			ID, Token, Role string
			Scopes          []string
		}
		body := do("auth/tokens", owner, `{"name":"Docs","kind":"other","scopes":["a2a.lease:docs"]}`, false, 200)
		if json.Unmarshal([]byte(body), &issued) != nil || issued.ID == "" || issued.Token == "" || issued.Role != "scoped" || len(issued.Scopes) != 1 || issued.Scopes[0] != "a2a.lease:docs" {
			t.Fatal("wrong scope")
		}
		grantID, grant = issued.ID, issued.Token
		attach := "a2a/connection-operations/" + ix.Connection.Operation + "/attach"
		data := `{"credential_id":"` + grantID + `"}`
		do(attach, owner, data, false, 409)
		do(attach, owner, data, true, 200)
		do(attach, owner, data, true, 409)
	}
	if tokens, err := st.DeviceTokens(ctx); err != nil || len(tokens) != 2 {
		t.Fatal("credential count", err, len(tokens))
	}
	do(pull, owner, "{}", false, 403)
	for range 2 {
		if body := do(pull, grant, "{}", false, 200); !strings.Contains(body, `"leases":[]`) {
			t.Fatal("not an empty pull")
		}
	}
	eventually(t, 3*time.Second, "one condition wake", func() bool {
		if n.sent() == 0 {
			return false
		}
		due, e := mgr.DueConnections(ctx, time.Now())
		return e == nil && len(due) == 0
	})
	n.mu.Lock()
	sends, _ := json.Marshal(n.sends)
	n.mu.Unlock()
	encoded, _ := json.Marshal(ix)
	history := string(encoded) + textOf(res) + string(sends)
	if strings.Contains(history, grant) || strings.Contains(history, owner) || strings.Count(string(sends), "resolved with state contact") != 1 || !strings.Contains(string(sends), session) {
		t.Fatal("expected one sanitized contact notification on Main")
	}
	if tasks, err := mgr.PeerTasks(ctx, managerstore.PeerTaskFilter{Limit: 10}); err != nil || len(tasks) != 0 {
		t.Fatal("unexpected task")
	}
	if _, err := st.RevokeDeviceToken(ctx, grantID); err != nil {
		t.Fatal(err)
	}
	h.revoked(grantID)
	do(pull, grant, "{}", false, 401)
}
