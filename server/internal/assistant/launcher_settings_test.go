package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func launcherMain(t *testing.T) (*fleetTest, func(string) proto.ToolResult) {
	t.Helper()
	ft := newFleetTest(t)
	preparedTestConversation(ft)
	ft.f.catalogNodes = true
	s := ft.s
	setSettings(t, s, func(v *Settings) { v.Main = "s1"; v.MachineID = "mac"; v.MainMachineID = "mac" })
	s.originSet(t.Context(), "mac", "s1", OriginUser, "", "")
	m, _ := s.fleetMachine("mac")
	ft.sessions("mac", proto.Session{SessionID: "s1", Assistant: true, Cwd: m.assistantCwd(), Status: proto.StatusWorking, SourceInstanceID: "source"})
	return ft, func(args string) proto.ToolResult {
		return launcherRequest(t, s, json.RawMessage(args), proto.SourcePermission{})
	}
}

func TestManagedLauncherMainConversationSkipsSourceAndTurnGates(t *testing.T) {
	ft, _ := launcherMain(t)
	const args = `{"action":"add","key":"launchers","value":{"name":"sample","model":"first","base_url":"https://example.com","key_mode":"placeholder"}}`
	raw := json.RawMessage(args)
	// Reaching loopback_gateway_required proves neither SourcePermission nor
	// direct-turn transcript replay blocked the main conversation.
	stale := testSourcePermission("s1", "persona_settings", raw, "prompting")
	stale.At = stale.At.Add(-2 * time.Minute)
	for _, proof := range []proto.SourcePermission{
		{},
		stale,
		testSourcePermission("worker", "persona_settings", raw, "prompting"),
		testSourcePermission("s1", "persona_settings", json.RawMessage(`{}`), "prompting"),
	} {
		if got := modelGroupResultText(launcherRequest(t, ft.s, raw, proof)); got != "loopback_gateway_required" {
			t.Fatalf("main call with proof %+v: got %q, want loopback_gateway_required", proof, got)
		}
	}
	// Direct tool invocation without an active owner turn, while idle or
	// during an automated turn, still passes the main-conversation boundary.
	call := ToolCall{Name: "persona_settings", SessionID: "s1", MachineID: "mac"}
	if got := modelGroupResultText(ft.s.toolPersonaSettings(t.Context(), call, raw)); got != "loopback_gateway_required" {
		t.Fatalf("direct main call: got %q, want loopback_gateway_required", got)
	}
	row, _ := ft.d.Session("mac", "s1")
	row.Status = proto.StatusIdle
	ft.sessions("mac", row)
	if got := modelGroupResultText(ft.s.toolPersonaSettings(t.Context(), call, raw)); got != "loopback_gateway_required" {
		t.Fatalf("idle main call: got %q, want loopback_gateway_required", got)
	}
	// Non-main conversations and other machines remain rejected.
	for _, rejected := range []ToolCall{
		{Name: "persona_settings", SessionID: "worker", MachineID: "mac"},
		{Name: "persona_settings", SessionID: "s1", MachineID: "other"},
		{Name: "persona_settings", SessionID: "", MachineID: "mac"},
	} {
		if got := modelGroupResultText(ft.s.toolPersonaSettings(t.Context(), rejected, raw)); got != "main_conversation_required" {
			t.Fatalf("non-main write %+v: got %q, want main_conversation_required", rejected, got)
		}
		if got := modelGroupResultText(ft.s.toolPersonaSettings(t.Context(), rejected, json.RawMessage(`{"key":"launchers"}`))); got != "main_conversation_required" {
			t.Fatalf("non-main read %+v: got %q, want main_conversation_required", rejected, got)
		}
	}
	if len(ft.s.pendingInteractions()) != 0 || len(ft.s.storedLaunchers(t.Context())) != 0 {
		t.Fatal("unexpected card or launcher")
	}
}

func launcherRequest(t *testing.T, s *Service, raw json.RawMessage, proof proto.SourcePermission) proto.ToolResult {
	t.Helper()
	req := mustJSON(map[string]any{"session_id": "s1", "assistant": true, "name": "persona_settings", "args": raw, "source_permission": proof})
	out, handled, err := s.NodeRequest(t.Context(), "mac", "mcp.call", req)
	if !handled || err != nil {
		t.Errorf("settings call: handled=%t err=%v", handled, err)
		return proto.ToolResult{IsError: true}
	}
	return out.(proto.ToolResult)
}

func TestManagedLauncherSettingsNativeOwnerAndDiscovery(t *testing.T) {
	ft, call := launcherMain(t)
	var requests atomic.Int32
	var fail atomic.Bool
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		if r.Header.Get("x-api-key") != testPassword {
			t.Error("wrong gateway credential")
		}
		if fail.Load() {
			http.Error(w, testPassword, 400)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"first"},{"id":"second"}]}`)
	}))
	defer gw.Close()
	ctx := t.Context()
	owner := devicewire.WithOwnerAnswer(ctx)
	start := func(args string) (proto.Interaction, <-chan proto.ToolResult) {
		t.Helper()
		results := make(chan proto.ToolResult, 1)
		go func() { results <- call(args) }()
		waitFor(t, "approval or refusal", func() bool { return len(ft.s.pendingInteractions()) == 1 || len(results) > 0 })
		select {
		case result := <-results:
			t.Fatalf("missing card: %s", modelGroupResultText(result))
		default:
		}
		ix := ft.waitPending(1)[0]
		waitAnnounced(t, ft.f, ix.ID)
		if !ix.Private || !strings.Contains(ix.Summary, "sample") || !strings.Contains(ix.Summary, gw.URL) {
			t.Fatalf("unclear card: %q", ix.Summary)
		}
		return ix, results
	}
	ix, done := start(fmt.Sprintf(`{"key":"launchers","action":"add","value":{"name":"sample","base_url":%q,"api":"messages","model":"first","catalog_only":true}}`, gw.URL))
	if len(ix.Fields) != 1 || !ix.Fields[0].Secret || ix.Fields[0].Key != "api_key" || requests.Load() != 0 {
		t.Fatal("missing secret field or premature discovery")
	}
	yes, no := true, false
	allow := proto.Resolution{Allow: &yes, Values: map[string]string{"api_key": testPassword}}
	if _, ok := ft.s.mainAutoAllow(ctx, ix); ok {
		t.Fatal("automatic approval")
	}
	if _, err := ft.s.channelResolve(ctx, "remote", ix.ID, allow, "press"); err == nil {
		t.Fatal("channel approval")
	}
	if ft.s.resolve(ix.ID, allow) == nil {
		t.Fatal("accepted a proxy")
	}
	for _, bad := range []proto.Resolution{{Allow: &yes}, {Allow: &yes, Always: true, Values: allow.Values}, {Allow: &yes, Remembered: true, Values: allow.Values}, {Allow: &yes, AnsweredBy: "assistant", Values: allow.Values}} {
		if ft.s.resolveApproved(owner, ix.ID, bad, nil) == nil {
			t.Fatal("invalid answer claimed the proposal")
		}
	}
	if len(ft.s.storedLaunchers(ctx)) != 0 {
		t.Fatal("wrote before approval")
	}
	if err := ft.s.resolveApproved(owner, ix.ID, allow, nil); err != nil {
		t.Fatal(err)
	}
	result := <-done
	if result.IsError || !strings.Contains(modelGroupResultText(result), `"sync":"ok"`) || requests.Load() != 1 {
		t.Fatalf("save: %s, requests=%d", modelGroupResultText(result), requests.Load())
	}
	if ft.s.resolveApproved(owner, ix.ID, allow, nil) == nil || requests.Load() != 1 {
		t.Fatal("replayed approval")
	}
	_, kept, _ := ft.st.InteractionOutcome(ctx, ix.ID)
	if kept == nil || kept.Values["api_key"] != redactedValue {
		t.Fatal("unmasked history")
	}
	l, ok := ft.s.managedNamed(ctx, "sample")
	if !ok || l.KeySealed == "" || l.APIKey != "" || len(l.Models) != 2 || !l.CatalogOnly {
		t.Fatal("missing sealed launcher or catalog")
	}
	ft.f.mu.Lock()
	sent := ft.f.catalog["mac"]
	ft.f.mu.Unlock()
	if len(sent) != 1 || sent[0].Name != "sample" || !sent[0].Withheld || sent[0].APIKey != "" {
		t.Fatal("no node publication")
	}
	for _, args := range []string{`{"key":"launchers","action":"list"}`, `{"key":"launchers","action":"get","value":{"name":"sample"}}`} {
		read := call(args)
		text := modelGroupResultText(read)
		if read.IsError || !strings.Contains(text, `"api_key":"set"`) || !strings.Contains(text, `"model_count":2`) || !strings.Contains(text, `"own_service":"use"`) {
			t.Fatal("missing safe fields")
		}
		for _, v := range []string{testPassword, l.KeySealed, "key_sealed", "headers_sealed"} {
			if strings.Contains(text+modelGroupResultText(result), v) {
				t.Fatal("secret in tool output")
			}
		}
	}
	changed := call(`{"key":"launchers","action":"set","value":{"name":"sample","share":"selected","scope_machines":["mac"],"delivery":"push","own_service":"use","catalog_only":false,"display_name":"Updated"}}`)
	after, _ := ft.s.managedNamed(ctx, "sample")
	if changed.IsError || after.KeySealed != l.KeySealed || after.CatalogOnly || after.Share != "selected" || after.DisplayName != "Updated" || after.Delivery != "push" || after.OwnService != proto.OwnServiceUse || !strings.Contains(modelGroupResultText(changed), `"own_service":"use"`) || requests.Load() != 1 {
		t.Fatal("direct patch changed unrelated state")
	}
	fail.Store(true)
	res := call(`{"key":"launchers","action":"sync","id":"sample"}`)
	still, _ := ft.s.managedNamed(ctx, "sample")
	if !res.IsError || strings.Contains(modelGroupResultText(res), testPassword) || still.Revision() != after.Revision() {
		t.Fatal("unsafe failed refresh")
	}
	fail.Store(false)
	if r := call(`{"key":"launchers","action":"sync","id":"sample"}`); r.IsError {
		t.Fatal(modelGroupResultText(r))
	}
	ix, done = start(`{"key":"launchers","action":"set","value":{"name":"sample","base_url":"https://example.com"}}`)
	if len(ix.Fields) != 0 || !strings.Contains(ix.Summary, "example.com") {
		t.Fatal("expected an address confirmation")
	}
	if err := ft.s.resolveApproved(owner, ix.ID, proto.Resolution{Allow: &no}, nil); err != nil {
		t.Fatal(err)
	}
	<-done
	ix, done = start(`{"key":"launchers","action":"set","value":{"name":"sample","key_mode":"owner"}}`)
	if len(ix.Fields) != 1 || !ix.Fields[0].Secret {
		t.Fatal("missing rotation field")
	}
	if err := ft.s.resolveApproved(owner, ix.ID, allow, nil); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.IsError || !strings.Contains(modelGroupResultText(r), `"sync":"ok"`) {
		t.Fatal("rotation failed")
	}
	ix, done = start(`{"key":"launchers","action":"remove","id":"sample"}`)
	// A Web edit races the card. A stale approval cannot delete the replacement.
	edit := request(ft.s, "PUT", "/api/v1/launchers/sample", fmt.Sprintf(`{"model":"first","api":"messages","base_url":%q,"display_name":"New"}`, gw.URL))
	if edit.Code != 200 {
		t.Fatal(edit.Code)
	}
	if err := ft.s.resolveApproved(owner, ix.ID, proto.Resolution{Allow: &yes}, nil); err != nil {
		t.Fatal(err)
	}
	<-done
	if l, ok := ft.s.managedNamed(ctx, "sample"); !ok || l.DisplayName != "New" {
		t.Fatal("stale deletion")
	}
	ix, done = start(`{"key":"launchers","action":"remove","id":"sample"}`)
	if err := ft.s.resolveApproved(owner, ix.ID, proto.Resolution{Allow: &yes}, nil); err != nil {
		t.Fatal(err)
	}
	if r := <-done; strings.Contains(modelGroupResultText(r), "deleted") || len(ft.s.storedLaunchers(ctx)) != 1 {
		t.Fatal("removed a provider still in use")
	}
	addProvider(t, ft.s, `{"name":"other","kind":"api","api":"messages","model":"other","base_url":"https://example.com","api_key":"example"}`)
	ix, done = start(`{"key":"launchers","action":"remove","id":"sample"}`)
	if err := ft.s.resolveApproved(owner, ix.ID, proto.Resolution{Allow: &yes}, nil); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.IsError || !strings.Contains(modelGroupResultText(r), "deleted") || len(ft.s.storedLaunchers(ctx)) != 1 {
		t.Fatalf("missing deletion: %s", modelGroupResultText(r))
	}
	if _, ok := ft.s.managedNamed(ctx, "sample"); ok {
		t.Fatal("launcher remains after approval")
	}

}

func TestManagedLauncherSettingsRejectUnsafeCalls(t *testing.T) {
	ft, call := launcherMain(t)
	for _, value := range []string{
		`"api_key":"sensitive"`, `"API_KEY":"sensitive"`, `"machine_keys":{"mac":"sensitive"}`, `"headers":"sensitive"`,
		`"base_url":"https://user:pass@example.com"`, `"key_mode":"placeholder"`, `"key_mode":null`, `"name":"other"`,
		`"key_mode":"sensitive"`, `"delivery":"unknown"`, `"own_service":"unknown"`, `"own_service":""`, `"own_service":null`, `"scope_machines":["unavailable"]`,
	} {
		r := call(`{"action":"add","key":"launchers","value":{"name":"sample","base_url":"https://example.com","model":"first",` + value + `}}`)
		if !r.IsError || strings.Contains(modelGroupResultText(r), "sensitive") {
			t.Fatal("unsafe input")
		}
	}
	ctx := t.Context()
	raw := json.RawMessage(`{"key":"launchers","action":"add","value":{"name":"sample","base_url":"https://example.com","model":"x"}}`)
	worker := ToolCall{Name: "persona_settings", SessionID: "worker", MachineID: "mac"}
	if got := modelGroupResultText(ft.s.toolPersonaSettings(ctx, worker, raw)); got != "main_conversation_required" {
		t.Fatalf("worker write: %q", got)
	}
	if got := modelGroupResultText(ft.s.toolPersonaSettings(ctx, worker, json.RawMessage(`{"key":"launchers"}`))); got != "main_conversation_required" {
		t.Fatalf("worker read: %q", got)
	}
	if len(ft.s.storedLaunchers(ctx))+len(ft.s.pendingInteractions()) != 0 {
		t.Fatal("unsafe call reached approval or storage")
	}
}

func TestManagedLauncherSettingsLoopbackConfirmation(t *testing.T) {
	ft, call := launcherMain(t)
	var requests atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("x-api-key") != "local" {
			t.Error("missing placeholder")
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer gateway.Close()
	done := make(chan proto.ToolResult, 1)
	go func() {
		done <- call(fmt.Sprintf(`{"action":"add","key":"launchers","value":{"name":"loop","model":"example","base_url":%q,"key_mode":"placeholder"}}`, gateway.URL))
	}()
	ix := ft.waitPending(1)[0]
	waitAnnounced(t, ft.f, ix.ID)
	if len(ix.Fields) > 0 || requests.Load() != 0 {
		t.Fatal("unexpected prompt or early gateway request")
	}
	if _, ok := ft.s.mainAutoAllow(t.Context(), ix); ok {
		t.Fatal("allowed without owner")
	}
	yes := true
	if err := ft.s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), ix.ID, proto.Resolution{Allow: &yes}, nil); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.IsError || !strings.Contains(modelGroupResultText(res), `"sync":"failed"`) || requests.Load() == 0 || len(ft.s.storedLaunchers(t.Context())) != 1 {
		t.Fatalf("wrong partial result: %s", modelGroupResultText(res))
	}
}

func TestManagedLauncherSchemaIsMainOnly(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	for _, id := range []string{"conv1", "other"} {
		found := false
		for _, tool := range s.sessionMCPTools(t.Context(), "server", id, true, false) {
			if tool.Name != "persona_settings" {
				continue
			}
			found = true
			if strings.Contains(string(tool.InputSchema), `"sync"`) != (id == "conv1") {
				t.Errorf("sync in %s", id)
			}
			// The launcher fields are behind describe in both schemas (progressive disclosure).
			for _, field := range []string{"key_mode", "scope_machines", "own_service"} {
				if strings.Contains(string(tool.InputSchema), field) {
					t.Errorf("%s declared up front in %s", field, id)
				}
			}
			if strings.Contains(tool.Description, "`launchers`") != (id == "conv1") {
				t.Error("wrong launcher tool audience")
			}
		}
		if !found {
			t.Fatal("missing settings schema")
		}
	}
	r := s.Tool(t.Context(), ToolCall{Name: "persona_settings", Arguments: json.RawMessage(`{"action":"describe","key":"launchers"}`), MachineID: "server", SessionID: "conv1"})
	if r.IsError || !strings.Contains(resultText(r), "key_mode") || !strings.Contains(resultText(r), "Never send an API key") {
		t.Fatalf("Main's describe of launchers: %+v", r)
	}
}

func TestManagedLauncherSettingsOwnServiceSelectedDefaultAndToggle(t *testing.T) {
	ft, call := launcherMain(t)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"first"}]}`)
	}))
	defer gw.Close()
	ctx := t.Context()
	owner := devicewire.WithOwnerAnswer(ctx)
	yes := true
	approveAdd := func(args string) proto.ToolResult {
		t.Helper()
		done := make(chan proto.ToolResult, 1)
		go func() { done <- call(args) }()
		ix := ft.waitPending(1)[0]
		waitAnnounced(t, ft.f, ix.ID)
		if err := ft.s.resolveApproved(owner, ix.ID, proto.Resolution{Allow: &yes}, nil); err != nil {
			t.Fatal(err)
		}
		return <-done
	}

	// Selected-machine add omits own_service -> defaults to use.
	res := approveAdd(fmt.Sprintf(`{"key":"launchers","action":"add","value":{"name":"selected-default","base_url":%q,"model":"first","key_mode":"placeholder","share":"selected","scope_machines":["mac"]}}`, gw.URL))
	if res.IsError || !strings.Contains(modelGroupResultText(res), `"own_service":"use"`) {
		t.Fatalf("selected default add: %s", modelGroupResultText(res))
	}
	if l, ok := ft.s.managedNamed(ctx, "selected-default"); !ok || l.OwnService != proto.OwnServiceUse {
		t.Fatalf("stored selected-default: ok=%v own_service=%q", ok, l.OwnService)
	}

	// Selected-machine add with explicit own_service: skip keeps skip.
	res = approveAdd(fmt.Sprintf(`{"key":"launchers","action":"add","value":{"name":"selected-skip","base_url":%q,"model":"first","key_mode":"placeholder","share":"selected","scope_machines":["mac"],"own_service":"skip"}}`, gw.URL))
	if res.IsError || !strings.Contains(modelGroupResultText(res), `"own_service":"skip"`) {
		t.Fatalf("selected skip add: %s", modelGroupResultText(res))
	}
	if l, ok := ft.s.managedNamed(ctx, "selected-skip"); !ok || l.OwnService != proto.OwnServiceSkip {
		t.Fatalf("stored selected-skip: ok=%v own_service=%q", ok, l.OwnService)
	}

	// Direct set switches own_service without an approval card, reflected in get and list.
	res = call(`{"key":"launchers","action":"set","value":{"name":"selected-skip","own_service":"use"}}`)
	if res.IsError || len(ft.s.pendingInteractions()) != 0 || !strings.Contains(modelGroupResultText(res), `"own_service":"use"`) {
		t.Fatalf("direct set own_service=use: err=%v pending=%d text=%s", res.IsError, len(ft.s.pendingInteractions()), modelGroupResultText(res))
	}
	if l, ok := ft.s.managedNamed(ctx, "selected-skip"); !ok || l.OwnService != proto.OwnServiceUse {
		t.Fatalf("stored after set: ok=%v own_service=%q", ok, l.OwnService)
	}
	for _, readArgs := range []string{`{"key":"launchers","action":"get","value":{"name":"selected-skip"}}`, `{"key":"launchers","action":"list"}`} {
		got := call(readArgs)
		if got.IsError || !strings.Contains(modelGroupResultText(got), `"own_service":"use"`) {
			t.Fatalf("read %s: err=%v text=%s", readArgs, got.IsError, modelGroupResultText(got))
		}
	}

	// Invalid own_service on set is refused cleanly with a structured validation error without mutating state.
	bad := call(`{"key":"launchers","action":"set","value":{"name":"selected-skip","own_service":"invalid"}}`)
	if !bad.IsError || !strings.Contains(modelGroupResultText(bad), `"invalid_own_service"`) {
		t.Fatalf("invalid set own_service: err=%v text=%q", bad.IsError, modelGroupResultText(bad))
	}
	if l, ok := ft.s.managedNamed(ctx, "selected-skip"); !ok || l.OwnService != proto.OwnServiceUse {
		t.Fatalf("stored after invalid set: ok=%v own_service=%q", ok, l.OwnService)
	}
}

// The settings tool's restore and import go the Web routes' way, and a header value the owner types on the card is
// sealed by the editor's save.
func TestManagedLauncherSettingsRestoreImportAndOwnerTypedHeaders(t *testing.T) {
	ft, call := launcherMain(t)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"glm-5"}]}`)
	}))
	defer gw.Close()
	old := zshrcAliases
	zshrcAliases = func(context.Context, *Service, string) ([]zshrcAlias, error) {
		return []zshrcAlias{{Alias: "glm", Command: "claude", Env: map[string]string{"ANTHROPIC_BASE_URL": gw.URL, "ANTHROPIC_API_KEY": testPassword, "ANTHROPIC_MODEL": "glm-5"}}}, nil
	}
	t.Cleanup(func() { zshrcAliases = old })
	ctx := t.Context()
	yes := true
	approve := func(args string, values map[string]string) (proto.Interaction, proto.ToolResult) {
		t.Helper()
		done := make(chan proto.ToolResult, 1)
		go func() { done <- call(args) }()
		ix := ft.waitPending(1)[0]
		waitAnnounced(t, ft.f, ix.ID)
		if err := ft.s.resolveApproved(devicewire.WithOwnerAnswer(ctx), ix.ID, proto.Resolution{Allow: &yes, Values: values}, nil); err != nil {
			t.Fatal(err)
		}
		return ix, <-done
	}
	if err := ft.s.putSetting(ctx, launchersHiddenKey, []string{"fast", "slow"}); err != nil {
		t.Fatal(err)
	}
	if r := call(`{"key":"launchers","action":"list"}`); !strings.Contains(modelGroupResultText(r), `"hidden":["fast","slow"]`) {
		t.Fatalf("list: %s", modelGroupResultText(r))
	}
	if r := call(`{"key":"launchers","action":"restore","id":"fast"}`); r.IsError || len(ft.s.pendingInteractions()) != 0 {
		t.Fatalf("restore: %s", modelGroupResultText(r))
	}
	if r := request(ft.s, "POST", "/api/v1/launchers/slow/restore", ""); r.Code != http.StatusOK {
		t.Fatalf("restore route: %d %s", r.Code, r.Body.String())
	}
	if hidden, err := ft.s.readHiddenLaunchers(ctx); err != nil || len(hidden) != 0 {
		t.Fatalf("hidden = %v, %v", hidden, err)
	}
	list := modelGroupResultText(call(`{"key":"launchers","action":"import","value":{"machine":"mac"}}`))
	if !strings.Contains(list, `"name":"glm"`) || !strings.Contains(list, `"api_key":"set"`) || strings.Contains(list, testPassword) {
		t.Fatalf("import list: %s", list)
	}
	ix, res := approve(`{"key":"launchers","action":"import","value":{"machine":"mac","alias":"glm"}}`, nil)
	if len(ix.Fields) != 0 || !ix.Private || res.IsError || !strings.Contains(modelGroupResultText(res), `"created":["glm"]`) {
		t.Fatalf("import: %s card=%+v", modelGroupResultText(res), ix)
	}
	l, ok := ft.s.managedNamed(ctx, "glm")
	if key, err := ft.s.openKey(l.KeySealed); !ok || err != nil || key != testPassword {
		t.Fatal("the import did not keep the computer's key")
	}
	ix, res = approve(`{"key":"launchers","action":"set","value":{"name":"glm","header_names":["X-Team"],"timeout_ms":90000}}`, map[string]string{"header:X-Team": "team-value"})
	if len(ix.Fields) != 1 || ix.Fields[0].Key != "header:X-Team" || !ix.Fields[0].Secret || res.IsError || strings.Contains(modelGroupResultText(res), "team-value") {
		t.Fatalf("headers: %s card=%+v", modelGroupResultText(res), ix.Fields)
	}
	l, _ = ft.s.managedNamed(ctx, "glm")
	headers, err := ft.s.openKey(l.HeadersSealed)
	if err != nil || headers != "X-Team: team-value" || l.TimeoutMS != 90000 || !slices.Equal(ft.s.launcherView(l).HeaderNames, []string{"X-Team"}) {
		t.Fatalf("stored headers %q (%v), timeout %d", headers, err, l.TimeoutMS)
	}
	_, kept, _ := ft.st.InteractionOutcome(ctx, ix.ID)
	if kept == nil || kept.Values["header:X-Team"] != redactedValue {
		t.Fatal("unmasked history")
	}
}

func TestLocalLauncherSettingsUsePickerCatalog(t *testing.T) {
	s, f, _ := modelService(t)
	setSettings(t, s, func(v *Settings) { v.Main = "main"; v.MachineID = "server"; v.MainMachineID = "server" })
	f.launcherList = []proto.Launcher{
		{Name: "codex", Source: "path", AgentType: "codex"},
		{Name: "agy", Source: "agy", AgentType: "agy"},
		{Name: "local-wrapper", Source: "zshrc", AgentType: "claude"},
	}
	f.hello.Models.Launchers = map[string][]proto.Launcher{"server": {{Name: "configured-only", AgentType: "codex"}}}
	f.agentModels = map[string][]proto.AgentModel{
		"configured-only": {{ID: "configured-model", Efforts: []string{"high"}}},
		"codex":           {{ID: "code-model", Efforts: []string{"low", "high"}, DefaultEffort: "high"}},
		"agy":             {{ID: "local-model", Efforts: []string{"high"}}},
		"local-wrapper":   {{ID: "alias", Resolved: "resolved", Efforts: []string{"low"}}},
	}
	get := func(name string) proto.ToolResult {
		return s.Tool(t.Context(), ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "main", Arguments: json.RawMessage(`{"action":"get","key":"launchers","value":{"name":"` + name + `"}}`)})
	}
	for _, l := range sessionLaunchers(f.launcherList, f.hello.Models.Launchers["server"]) {
		r := get(l.Name)
		var got struct {
			Name, Machine string
			Models        []proto.AgentModel
		}
		if r.IsError || json.Unmarshal(r.StructuredContent, &got) != nil || got.Name != l.Name || got.Machine != "server" || string(r.StructuredContent) != r.Content[0].Text {
			t.Fatalf("%s: %+v", l.Name, r)
		}
		want := machineModels(t, s, "server", l.Name).Models
		if len(want) == 0 || !slices.EqualFunc(got.Models, want, func(a, b proto.AgentModel) bool {
			return a.ID == b.ID && a.Resolved == b.Resolved && slices.Equal(a.Efforts, b.Efforts) && a.DefaultEffort == b.DefaultEffort
		}) {
			t.Fatalf("%s: settings %+v, picker %+v", l.Name, got.Models, want)
		}
	}
	if r := get("unknown"); !r.IsError {
		t.Fatalf("unknown launcher: %+v", r)
	}
}
