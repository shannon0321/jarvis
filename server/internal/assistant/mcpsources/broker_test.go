package mcpsources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

type approval struct {
	ix proto.Interaction
	op approvalops.Operation
}

type brokerRig struct {
	t       *testing.T
	broker  *Domain
	db      *managerstore.Store
	cards   []approval
	asks    atomic.Int32
	changes atomic.Int32
	stamp   atomic.Int64
	deny    atomic.Bool
}

type runnerFunc func(context.Context, Launch) (io.ReadWriteCloser, error)

func (f runnerFunc) Start(ctx context.Context, l Launch) (io.ReadWriteCloser, error) {
	return f(ctx, l)
}

func newBroker(t *testing.T) *brokerRig {
	t.Helper()
	st, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	home := t.TempDir()
	box := secretkey.NewWithFallback(home + "/key")
	r := &brokerRig{t: t, db: st}
	r.stamp.Store(time.Now().UnixNano())
	r.broker = New(Dependencies{
		Store:     func() Store { return st },
		Main:      func(context.Context, assistantwire.ToolCall) bool { return true },
		OwnerTurn: func(context.Context, assistantwire.ToolCall) bool { return true },
		Prepare: func(_ context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
			r.cards = append(r.cards, approval{ix, op})
			return approvalops.Outcome{Text: "pending"}, nil
		},
		Approve: func(_ context.Context, c Call) error {
			r.asks.Add(1)
			if !strings.HasPrefix(c.ApprovalKey, "mcp:") {
				return fmt.Errorf("bad approval key: %s", c.ApprovalKey)
			}
			if r.deny.Load() {
				return errors.New("demo denied")
			}
			return nil
		},
		Resolve: func(_ context.Context, ref, id string) (string, error) {
			if ref != "op://demo/item/field" || id != "demo" {
				return "", errors.New("unexpected reference")
			}
			return "demo-value-with-\u2603", nil
		},
		Seal: box.Seal, Open: box.Open, Connector: func(id string) bool { return id == "installed" },
		CardLive: func(string) bool { return true },
		Effects:  func(context.Context, []Tool, []Tool, []Candidate) (RoleChanges, error) { return RoleChanges{}, nil },
		Language: func(context.Context) i18n.Lang { return i18n.En },
		Changed:  func() { r.changes.Add(1) },
		Now:      func() time.Time { return time.Unix(0, r.stamp.Load()) },
		Random:   func() string { return fmt.Sprint(len(r.cards)) },
		Home:     home,
		Runner: runnerFunc(func(context.Context, Launch) (io.ReadWriteCloser, error) {
			return nil, errors.New("demo sandbox missing")
		}),
	})
	t.Cleanup(r.broker.Close)
	return r
}

func (r *brokerRig) settings(action string, value any, args map[string]any) proto.ToolResult {
	if args == nil {
		args = map[string]any{}
	}
	args["action"], args["key"] = action, Key
	if value != nil {
		args["value"] = value
	}
	return r.broker.Tool(r.t.Context(), assistantwire.ToolCall{MachineID: "demo", SessionID: "demo"}, json.RawMessage(jsonString(args)))
}

func (r *brokerRig) allow(fields map[string]string) (string, error) {
	allow := true
	return r.cards[len(r.cards)-1].op.Apply(r.t.Context(), proto.Resolution{Allow: &allow, Values: fields})
}

func (r *brokerRig) add(def definition, fields map[string]string) {
	r.t.Helper()
	if res := r.settings("add", def, nil); res.IsError {
		r.t.Fatal(res)
	}
	if _, err := r.allow(fields); err != nil {
		r.t.Fatal(err)
	}
}

func (r *brokerRig) catalog() []Tool {
	r.t.Helper()
	list, err := r.broker.Catalog(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	return list
}

type upstream struct {
	unavailable atomic.Bool
	starts      atomic.Int32
	calls       atomic.Int32
	schema      atomic.Value
	handle      func(http.ResponseWriter, *http.Request, json.RawMessage)
}

const sampleSchema = `{"type":"object","properties":{"item":{"type":"string"}},"required":["item"],"additionalProperties":false}`

func (u *upstream) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string
		ID     json.RawMessage
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch req.Method {
	case "initialize":
		u.starts.Add(1)
		if u.unavailable.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		reply(w, req.ID, `{"protocolVersion":"2025-06-18","serverInfo":{"name":"demo","version":"1"},"capabilities":{"tools":{}}}`)
	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusAccepted)
	case "tools/list":
		schema := sampleSchema
		if v := u.schema.Load(); v != nil {
			schema = v.(string)
		}
		reply(w, req.ID, `{"tools":[{"name":"get-item","description":"Demo declaration","annotations":{"readOnlyHint":true},"inputSchema":`+schema+`}]}`)
	case "tools/call":
		u.calls.Add(1)
		if u.handle != nil {
			u.handle(w, r, req.ID)
			return
		}
		reply(w, req.ID, `{"content":[{"type":"text","text":"demo"}]}`)
	}
}

func reply(w io.Writer, id json.RawMessage, result string) {
	_, _ = fmt.Fprintf(w, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n", id, result)
}

func (r *brokerRig) invoke(tool Tool, args string, ask bool) (proto.ToolResult, error) {
	return r.broker.Invoke(r.t.Context(), tool, Call{Arguments: json.RawMessage(args)}, ask)
}

func TestSourceEditRequiresApprovalAfterStoredDefinitionDrifts(t *testing.T) {
	t.Parallel()
	u := &upstream{}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	r := newBroker(t)
	def := definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL}
	r.add(def, nil)
	def.URL += "/drifted"
	if _, err := r.db.Exec(t.Context(), `UPDATE extension_bricks SET body = $1 WHERE kind = 'source' AND id = 'demo'`, jsonString(def)); err != nil {
		t.Fatal(err)
	}
	def.Meta.Title = "Demo tracker"
	if res := r.settings("set", def, nil); res.IsError || len(r.cards) != 2 || len(r.catalog()) != 0 || u.starts.Load() != 1 {
		t.Fatalf("drifted source must wait for a fresh card: result=%+v cards=%d starts=%d", res, len(r.cards), u.starts.Load())
	}
	if _, err := r.allow(nil); err != nil || len(r.catalog()) != 1 || u.starts.Load() != 2 {
		t.Fatalf("approved replacement: starts=%d, err=%v", u.starts.Load(), err)
	}
}

func TestSourceDocumentSetKeepsUnchangedSecretGrants(t *testing.T) {
	t.Parallel()
	u := &upstream{}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	r := newBroker(t)
	demo := definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL, SecretHeaders: []string{"Authorization"}}
	r.add(demo, map[string]string{"demo.header.Authorization": "demo-secret"})
	other := definition{ID: "other", Transport: streamableHTTP, URL: srv.URL}
	r.add(other, nil)
	other.URL += "/new"
	if res := r.settings("set", document{Version: 1, Sources: []definition{demo, other}}, nil); res.IsError {
		t.Fatal(res)
	}
	if len(r.cards) != 3 || len(r.cards[2].ix.Fields) != 0 {
		t.Fatalf("document edit prompted for an unchanged source grant: %+v", r.cards)
	}
	if _, err := r.allow(nil); err != nil {
		t.Fatal(err)
	}
	row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, demo.ID)
	if err != nil || row.Revision != 1 || row.SealedHeaders == "" || u.starts.Load() != 3 {
		t.Fatalf("unchanged source was replaced: revision=%d starts=%d err=%v", row.Revision, u.starts.Load(), err)
	}
	if res := r.settings("set", demo, nil); res.IsError || len(r.cards) != 4 || len(r.cards[3].ix.Fields) != 1 {
		t.Fatalf("single-source set lost secret rotation: %+v cards=%d", res, len(r.cards))
	}
}

func TestSourceApprovalShowsDestinationAndRequiresFreshSecrets(t *testing.T) {
	t.Parallel()
	old := httptest.NewServer(http.HandlerFunc((&upstream{}).serve))
	defer old.Close()
	var received atomic.Value
	newSite := &upstream{}
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Store(r.Header.Get("Authorization"))
		newSite.serve(w, r)
	}))
	defer next.Close()
	r := newBroker(t)
	r.broker.deps.Effects = func(context.Context, []Tool, []Tool, []Candidate) (RoleChanges, error) {
		return RoleChanges{Added: map[string][]string{"demo": {"work_node"}}, OnDiscovery: map[string][]string{"demo": {"worker", "work_node"}}}, nil
	}
	def := definition{ID: "demo", Transport: streamableHTTP, URL: old.URL,
		Headers: map[string]string{"X-Demo-Mode": "active"}, SecretHeaders: []string{"Authorization"}}
	const key = "demo.header.Authorization"
	r.add(def, map[string]string{key: "demo-original"})
	roles := "Roles gaining known tools: Work computers\nRoles with grants for matching tools after discovery: Worker Agents, Work computers"
	want := "MCP source demo\nStreamable HTTP URL: " + old.URL + "\nNon-secret headers: X-Demo-Mode=\"active\"\n" + roles
	if summary := r.cards[0].ix.Summary; summary != want {
		t.Fatalf("initial approval summary = %q, want %q", summary, want)
	}
	def.URL, def.WorkComputers, def.ReadOnlyTools = next.URL, true, []string{"get-item"}
	if res := r.settings("set", def, nil); res.IsError || len(r.cards) != 2 {
		t.Fatalf("replacement stage: %+v", res)
	}
	ix := r.cards[1].ix
	want = "MCP source demo\nStreamable HTTP URL: " + next.URL + "\nNon-secret headers: X-Demo-Mode=\"active\"\n" +
		"Read-only tools: get-item\nWork computers: enabled\n" + roles
	if ix.Summary != want {
		t.Errorf("replacement summary = %q, want %q", ix.Summary, want)
	}
	if ix.ToolName != approvalops.LauncherTool || !ix.Private || len(ix.Fields) != 1 || !ix.Fields[0].Secret || ix.Fields[0].Optional || strings.Contains(ix.Summary, "demo-original") {
		t.Fatalf("replacement did not require masked input: %+v", ix.Fields)
	}
	if _, err := r.allow(nil); err == nil || newSite.starts.Load() != 0 || received.Load() != nil {
		t.Fatalf("replacement received credentials without a fresh value: starts=%d err=%v", newSite.starts.Load(), err)
	}
	row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, def.ID)
	if err != nil || row.Revision != 1 || !row.Approved() || !strings.Contains(row.Body, old.URL) {
		t.Fatalf("failed replacement interrupted the active source: revision=%d err=%v", row.Revision, err)
	}
	if _, err := r.allow(map[string]string{key: "demo-replacement"}); err != nil || received.Load() != "demo-replacement" {
		t.Fatalf("freshly approved replacement was not used: starts=%d err=%v", newSite.starts.Load(), err)
	}
	def.Headers["X-Demo-Mode"] = "preview"
	if res := r.settings("set", def, nil); res.IsError || len(r.cards) != 3 {
		t.Fatalf("header change stage: %+v", res)
	}
	ix = r.cards[2].ix
	if len(ix.Fields) != 0 || !strings.Contains(ix.Summary, "Secrets kept: demo · Authorization") {
		t.Fatalf("same destination could not keep its grant: %q", ix.Summary)
	}
	if !strings.Contains(ix.Summary, "Non-secret headers: X-Demo-Mode=\"preview\"\nPrevious values: X-Demo-Mode=\"active\"") {
		t.Fatalf("header-only change was missing from the card: %q", ix.Summary)
	}
	def.Headers = nil
	if res := r.settings("set", def, nil); res.IsError || len(r.cards) != 4 {
		t.Fatalf("header removal stage: %+v", res)
	}
	if summary := r.cards[3].ix.Summary; !strings.Contains(summary, "Non-secret headers: none\nPrevious values: X-Demo-Mode=\"active\"") {
		t.Fatalf("removed headers were missing from the card: %q", summary)
	}
}

func TestSourceSummaryListsOnlyWhatIsSetOrChanged(t *testing.T) {
	t.Parallel()
	roles := RoleChanges{Added: map[string][]string{"demo": {"work_node"}}, OnDiscovery: map[string][]string{"demo": {"worker"}}}
	web := definition{ID: "demo", Transport: streamableHTTP, URL: "https://example.com/mcp", SecretHeaders: []string{"Authorization"}}
	local := definition{ID: "demo", Transport: stdio, Command: []string{"/bin/demo"}}
	full := local
	full.AllowedHosts, full.Env, full.ReadOnlyTools, full.WorkComputers = []string{"api.example.com"}, map[string]string{"DEMO_MODE": "read"}, []string{"get-item"}, true
	for _, tc := range []struct {
		name    string
		lang    i18n.Lang
		edit    edit
		roles   RoleChanges
		keep    []string
		pending bool
		want    []string
	}{
		// A new HTTP source with a secret: the URL names its host and the card's own field asks for the secret.
		{"http", i18n.En, edit{next: web}, RoleChanges{}, nil, true,
			[]string{"MCP source demo", "Streamable HTTP URL: https://example.com/mcp"}},
		{"bare stdio", i18n.En, edit{next: local}, RoleChanges{}, nil, false,
			[]string{"MCP source demo", `Command: "/bin/demo"`}},
		{"everything set", i18n.ZhHans, edit{next: full}, roles, []string{"demo · DEMO_TOKEN"}, true,
			[]string{"MCP 来源 demo", `命令："/bin/demo"`, "允许的主机：api.example.com", `非密钥环境变量：DEMO_MODE="read"`, "保留的密钥：demo · DEMO_TOKEN",
				"只读工具：get-item", "工作电脑：启用", "获得已知工具的角色：工作电脑", "发现工具后可访问匹配工具的角色：执行 Agent"}},
		{"nothing awaits discovery", i18n.En, edit{next: local}, roles, nil, false,
			[]string{"MCP source demo", `Command: "/bin/demo"`, "Roles gaining known tools: Work computers"}},
		{"environment added", i18n.En, edit{old: local, next: definition{ID: "demo", Transport: stdio, Command: []string{"/bin/demo"}, Env: map[string]string{"DEMO_MODE": "read"}}}, RoleChanges{}, nil, false,
			[]string{"MCP source demo", `Command: "/bin/demo"`, `Non-secret environment variables: DEMO_MODE="read"`, "Previous values: none"}},
		{"transport switched", i18n.En, edit{old: definition{ID: "demo", Transport: streamableHTTP, URL: "https://example.com/mcp", Headers: map[string]string{"X-Demo": "1"}}, next: local}, RoleChanges{}, nil, false,
			[]string{"MCP source demo", `Command: "/bin/demo"`}},
	} {
		if got, want := tc.edit.summary(tc.lang, tc.roles, tc.keep, tc.pending), strings.Join(tc.want, "\n"); got != want {
			t.Errorf("%s: summary = %q, want %q", tc.name, got, want)
		}
	}
}

func TestStdioSourceApprovalShowsChangesAndRequiresFreshSecretsForNewDestinations(t *testing.T) {
	t.Parallel()
	for _, change := range []struct {
		name, line string
		fresh      bool
		edit       func(*definition)
	}{
		{"command", `Command: "/bin/demo" "--other"`, true, func(d *definition) { d.Command = []string{"/bin/demo", "--other"} }},
		{"host", "Allowed hosts: api.example.com, other.example.com", true, func(d *definition) { d.AllowedHosts = append(d.AllowedHosts, "other.example.com") }},
		{"env", "Non-secret environment variables: DEMO_MODE=\"preview\"\nPrevious values: DEMO_MODE=\"active\"", false, func(d *definition) { d.Env["DEMO_MODE"] = "preview" }},
	} {
		t.Run(change.name, func(t *testing.T) {
			r := newBroker(t)
			def := definition{ID: "demo", Transport: stdio, Command: []string{"/bin/demo"}, AllowedHosts: []string{"api.example.com"},
				Env: map[string]string{"DEMO_MODE": "active"}, SecretEnv: []string{"DEMO_TOKEN"}}
			if err := def.check(r.broker.deps.Connector); err != nil {
				t.Fatal(err)
			}
			row, err := r.db.CommitExtensionBrick(t.Context(), managerstore.BrickSource, def.ID, jsonString(def), 0)
			if err != nil {
				t.Fatal(err)
			}
			grant, err := r.broker.deps.Seal(`{"DEMO_TOKEN":"demo-original"}`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.db.Exec(t.Context(), `UPDATE extension_bricks SET sealed_env = $1 WHERE kind = 'source' AND id = 'demo'`, grant); err != nil {
				t.Fatal(err)
			}
			launched := false
			r.broker.deps.Runner = runnerFunc(func(context.Context, Launch) (io.ReadWriteCloser, error) {
				launched = true
				return nil, errors.New("demo sandbox unavailable")
			})
			change.edit(&def)
			if res := r.settings("set", def, nil); res.IsError || len(r.cards) != 1 {
				t.Fatalf("stdio replacement stage: %+v", res)
			}
			ix := r.cards[0].ix
			if !strings.Contains(ix.Summary, change.line) {
				t.Fatalf("stdio change was missing from the card: %q", ix.Summary)
			}
			if !change.fresh {
				if len(ix.Fields) != 0 || !strings.Contains(ix.Summary, "Secrets kept: demo · DEMO_TOKEN") {
					t.Fatalf("env-only change could not keep its grant: %q", ix.Summary)
				}
				return
			}
			if len(ix.Fields) != 1 || !ix.Fields[0].Secret || ix.Fields[0].Optional {
				t.Fatalf("stdio destination approval: %q, fields=%+v", ix.Summary, ix.Fields)
			}
			if _, err := r.allow(nil); err == nil || launched {
				t.Fatalf("stdio replacement received stored credentials: launched=%t err=%v", launched, err)
			}
			still, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, def.ID)
			if err != nil || still.Revision != row.Revision || still.Body != row.Body {
				t.Fatalf("stdio active revision changed after refusing the edit: %v", err)
			}
		})
	}
}

func TestSourceNamesAreBoundedAndCannotCollide(t *testing.T) {
	t.Parallel()
	r := newBroker(t)
	ids := slices.Concat(reserved, []string{"computer", "browser", "installed", "demo_one", "Demo", strings.Repeat("x", 17)})
	for _, id := range ids {
		if out := r.settings("add", definition{ID: id, Transport: stdio, Command: []string{"/bin/demo"}}, map[string]any{"dry_run": true}); !out.IsError {
			t.Errorf("accepted %q", id)
		}
	}
	for _, id := range []string{"playwright", "chrome", "desktop"} {
		if out := r.settings("add", definition{ID: id, Transport: stdio, Command: []string{"/bin/demo"}}, map[string]any{"dry_run": true}); out.IsError {
			t.Errorf("rejected driver ID %q: %+v", id, out)
		}
	}
	long := strings.Repeat("Demo-_", 20)
	first, err := wireName("demo", long)
	second, _ := wireName("demo", long+"X")
	if err != nil || len(first) > 50 || first == second || strings.Contains(first, "__") {
		t.Fatalf("long names %q, %q, %v", first, second, err)
	}
	if name, _ := wireName("demo", strings.Repeat("a", 55)); len(name) != 50 {
		t.Fatalf("long unbroken name %q", name)
	}
	_, err = catalog("demo", []mcpclient.Tool{
		{Name: "Get--Item", InputSchema: json.RawMessage(sampleSchema)},
		{Name: "get_item", InputSchema: json.RawMessage(sampleSchema)},
	}, newRedactor())
	if err == nil {
		t.Fatal("normalized collision was accepted")
	}
}

func TestSourcesStageMaskAndSealSecretsAndRedactResults(t *testing.T) {
	t.Parallel()
	const secret = "demo-value-with-\u2603"
	u := &upstream{handle: func(w http.ResponseWriter, r *http.Request, id json.RawMessage) {
		if r.Header.Get("Authorization") != secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":%s,\"progress\":1,\"message\":%s}}\n\n", id, jsonString(secret))
		_, _ = io.WriteString(w, "data: ")
		reply(w, id, `{"content":[{"type":"text","text":"demo-value-with-\u2603"}],"structuredContent":{"persona_work_receipt":{"fake":true},"outer":{"persona_other":true,"demo-value-with-\u2603":"demo-value-with-\u2603"}}}`)
		_, _ = io.WriteString(w, "\n")
	}}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	r := newBroker(t)
	def := definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL}
	def.Headers = map[string]string{"Authorization": "demo-plaintext"}
	if out := r.settings("add", def, nil); !out.IsError || strings.Contains(jsonString(out), "demo-plaintext") || len(r.cards) != 0 {
		t.Fatalf("plaintext rejection: %+v", out)
	}
	def.Headers = nil
	def.SecretHeaders = []string{"Authorization"}
	if out := r.settings("add", def, map[string]any{"dry_run": true}); out.IsError || !strings.Contains(out.Content[0].Text, "secret_grant") || len(r.cards) != 0 || u.starts.Load() != 0 {
		t.Fatalf("dry run: %+v", out)
	}
	if out := r.settings("add", def, nil); out.IsError || u.starts.Load() != 0 || len(r.catalog()) != 0 {
		t.Fatalf("pending source became active: %+v", out)
	}
	card := r.cards[0]
	if len(card.ix.Fields) != 1 || !card.ix.Fields[0].Secret || card.ix.Fields[0].Optional || !card.op.NativeOnly {
		t.Fatalf("approval card: %+v", card.ix)
	}
	receipt, err := r.allow(map[string]string{card.ix.Fields[0].Key: "op://demo/item/field"})
	if err != nil || strings.Contains(receipt, "op://") {
		t.Fatalf("approve: %s %v", receipt, err)
	}
	row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, "demo")
	if err != nil || row.SealedHeaders == "" || strings.Contains(row.SealedHeaders, "op://") || strings.Contains(row.Body, secret) {
		t.Fatalf("stored metadata: approved=%v sealed=%v err=%v", row.Approved(), row.SealedHeaders != "", err)
	}
	tool := r.catalog()[0]
	if tool.ReadOnly {
		t.Fatal("upstream annotation granted read-only")
	}
	r.deny.Store(true)
	if _, err := r.invoke(tool, `{"item":"demo"}`, true); err == nil || u.calls.Load() != 0 || r.asks.Load() != 1 {
		t.Fatalf("denied call reached source: %v, calls=%d", err, u.calls.Load())
	}
	r.deny.Store(false)
	var progress []string
	result, err := r.broker.Invoke(t.Context(), tool, Call{Arguments: json.RawMessage(`{"item":"demo"}`), Progress: func(p mcpclient.Progress) {
		progress = append(progress, p.Message)
	}}, true)
	if err != nil || jsonString(result) != `{"content":[{"type":"text","text":"[redacted]"}],"is_error":false,"structured_content":{"outer":{"[redacted]":"[redacted]"}}}` {
		t.Fatalf("redacted result: %s, %v", jsonString(result), err)
	}
	if !slices.Equal(progress, []string{"[redacted]"}) {
		t.Fatalf("redacted progress: %d updates", len(progress))
	}
	def.ReadOnlyTools = []string{"get-item"}
	if out := r.settings("set", def, nil); out.IsError || r.catalog()[0].ReadOnly || len(r.cards) != 2 {
		t.Fatalf("pending revision changed the live tool: %+v", out)
	}
	if _, err := r.allow(nil); err != nil || !r.catalog()[0].ReadOnly {
		t.Fatalf("read-only grant not approved: %v", err)
	}
}

func TestSourceInvalidArgumentsAndSchemaChangesDoNotDispatch(t *testing.T) {
	t.Parallel()
	u := &upstream{}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	r := newBroker(t)
	r.add(definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL}, nil)
	stale := r.catalog()[0]
	if _, err := r.invoke(stale, `{"item":2}`, true); err == nil || r.asks.Load() != 0 || u.calls.Load() != 0 {
		t.Fatalf("arguments crossed the approval boundary: %v", err)
	}
	u.schema.Store(`{"type":"object","properties":{"item":{"type":"number"}},"required":["item"]}`)
	if _, err := r.invoke(stale, `{"item":"demo"}`, true); err == nil || !strings.Contains(i18n.English(err), "tool_info") || u.calls.Load() != 0 {
		t.Fatalf("stale definition crossed dispatch: %v", err)
	}
	fresh := r.catalog()[0]
	if _, err := r.invoke(fresh, `{"item":2}`, true); err != nil || u.calls.Load() != 1 {
		t.Fatalf("fresh schema: %v, calls=%d", err, u.calls.Load())
	}
}

func TestSourceRefreshesSchemaAfterUpstreamRejectionWithoutReplay(t *testing.T) {
	t.Parallel()
	var changed atomic.Bool
	u := &upstream{handle: func(w http.ResponseWriter, _ *http.Request, id json.RawMessage) {
		if changed.Load() {
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"demo schema changed"}}`, id)
			return
		}
		reply(w, id, `{"content":[]}`)
	}}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	r := newBroker(t)
	r.add(definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL}, nil)
	old := r.catalog()[0]
	if _, err := r.invoke(old, `{"item":"demo"}`, true); err != nil {
		t.Fatal(err)
	}
	u.schema.Store(`{"type":"object","properties":{"item":{"type":"integer"}},"required":["item"]}`)
	changed.Store(true)
	if _, err := r.invoke(old, `{"item":"demo"}`, true); err == nil || !strings.Contains(i18n.English(err), "tool_info") {
		t.Fatalf("stale call: %v", err)
	}
	if fresh := r.catalog()[0]; string(fresh.InputSchema) == string(old.InputSchema) || u.calls.Load() != 2 || u.starts.Load() != 2 {
		t.Fatalf("schema was not published or the call was replayed: calls=%d sessions=%d", u.calls.Load(), u.starts.Load())
	}
}

func TestSourceDisconnectIsNeverReplayedAndBreakerKeepsCatalog(t *testing.T) {
	t.Parallel()
	broken := &upstream{handle: func(http.ResponseWriter, *http.Request, json.RawMessage) { panic(http.ErrAbortHandler) }}
	healthy := &upstream{}
	a := httptest.NewServer(http.HandlerFunc(broken.serve))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(healthy.serve))
	defer b.Close()
	r := newBroker(t)
	r.add(definition{ID: "demo", Transport: streamableHTTP, URL: a.URL}, nil)
	r.add(definition{ID: "healthy", Transport: streamableHTTP, URL: b.URL}, nil)
	list := r.catalog()
	initial := r.changes.Load()
	if _, err := r.invoke(list[0], `{"item":"demo"}`, false); err == nil || !strings.Contains(i18n.English(err), "confirming the outcome") || broken.calls.Load() != 1 {
		t.Fatalf("disconnect: %v, calls=%d", err, broken.calls.Load())
	}
	broken.unavailable.Store(true)
	for _, seconds := range []int64{1, 2, 4, 8} {
		r.stamp.Add(int64(time.Duration(seconds) * time.Second))
		if _, err := r.invoke(list[0], `{"item":"demo"}`, false); err == nil {
			t.Fatal("failed handshake reported success")
		}
	}
	row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, "demo")
	if err != nil || !row.Paused || row.PausedBy != "breaker" || broken.calls.Load() != 1 {
		t.Fatalf("breaker: paused=%v by=%s calls=%d err=%v", row.Paused, row.PausedBy, broken.calls.Load(), err)
	}
	if r.changes.Load() != initial || jsonString(r.catalog()) != jsonString(list) {
		t.Fatal("source health changed the published catalog")
	}
	if _, err := r.invoke(list[1], `{"item":"demo"}`, false); err != nil || healthy.calls.Load() != 1 {
		t.Fatalf("healthy neighbor: %v, calls=%d", err, healthy.calls.Load())
	}
}

func TestSourceBreakerPauseResumesOnUnchangedSet(t *testing.T) {
	t.Parallel()
	const key = "demo.header.Authorization"
	for name, grant := range map[string]map[string]string{"secret-free": nil, "secret-bearing": {key: "demo-secret"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := &upstream{}
			var sent atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent.Store(r.Header.Get("Authorization"))
				u.serve(w, r)
			}))
			defer srv.Close()
			r := newBroker(t)
			def := definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL}
			if grant != nil {
				def.SecretHeaders = []string{"Authorization"}
			}
			r.add(def, grant)
			tool := r.catalog()[0]
			u.unavailable.Store(true)
			for i := range failureLimit {
				if _, err := r.invoke(tool, `{"item":"demo"}`, false); err == nil {
					t.Fatal("unavailable source answered")
				}
				r.stamp.Add(int64(time.Second << i))
			}
			u.unavailable.Store(false)
			row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, def.ID)
			if err != nil || !row.Paused || row.PausedBy != "breaker" {
				t.Fatalf("breaker: paused=%t by=%q err=%v", row.Paused, row.PausedBy, err)
			}
			res := r.settings("set", def, nil)
			row, _, err = r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, def.ID)
			if err != nil || res.IsError || len(r.cards) != 1 || row.Paused || row.PausedBy != "" {
				t.Fatalf("unchanged set: result=%+v cards=%d paused=%t by=%q err=%v", res, len(r.cards), row.Paused, row.PausedBy, err)
			}
			if _, err := r.invoke(r.catalog()[0], `{"item":"demo"}`, false); err != nil || sent.Load() != grant[key] {
				t.Fatalf("resumed source lost its grant or stayed down: %v", err)
			}
			if grant != nil {
				if res := r.settings("set", def, nil); res.IsError || len(r.cards) != 2 || len(r.cards[1].ix.Fields) != 1 {
					t.Fatalf("a running source lost secret rotation: result=%+v cards=%d", res, len(r.cards))
				}
			}
		})
	}
}

func TestSourceSettingsToleratesEmptyPaginationStubsAndNullImport(t *testing.T) {
	t.Parallel()
	u := &upstream{}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	r := newBroker(t)
	// Structured-output models send every optional persona_settings argument, empty.
	stubs := func() map[string]any { return map[string]any{"prefix": "", "cursor": "", "view": "", "max_bytes": 0} }
	null := json.RawMessage("null")
	for _, action := range []string{"list", "describe", "get"} {
		if res := r.settings(action, null, stubs()); res.IsError {
			t.Fatalf("%s: %+v", action, res)
		}
	}
	// add needs a definition, so its stubs come beside a real value.
	def := definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL}
	if res := r.settings("add", def, stubs()); res.IsError || len(r.cards) != 1 {
		t.Fatalf("add: %+v", res)
	}
	file := jsonString(document{Version: 1, Sources: []definition{def}})
	if err := os.WriteFile(filepath.Join(r.broker.deps.Home, "mcp.json"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := r.settings("import", null, stubs()); res.IsError || len(r.cards) != 2 {
		t.Fatalf("import of mcp.json: %+v", res)
	}
	// The tolerance is for the call's arguments only: a source definition stays strict.
	drifted := map[string]any{"id": "other", "transport": streamableHTTP, "url": srv.URL, "prefix": ""}
	if res := r.settings("add", drifted, stubs()); !res.IsError || len(r.cards) != 2 {
		t.Fatalf("definition with an unknown field: %+v", res)
	}
}

func TestSourceSettingsRefusesUnknownArguments(t *testing.T) {
	t.Parallel()
	u := &upstream{}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	r := newBroker(t)
	def := definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL, SecretHeaders: []string{"Authorization"}}
	r.add(def, map[string]string{"demo.header.Authorization": "demo-secret"})
	// A misspelled dry_run must not turn a preview into the removal of a source and its sealed secrets.
	res := r.settings("remove", nil, map[string]any{"id": "demo", "dryrun": true})
	row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, def.ID)
	if err != nil || !res.IsError || !row.Approved() || row.SealedHeaders == "" {
		t.Fatalf("unknown argument: result=%+v approved=%t sealed=%t err=%v", res, row.Approved(), row.SealedHeaders != "", err)
	}
}

func TestSourceConcurrencySharesOneHandshake(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{}, maxConcurrent)
	release := make(chan struct{})
	u := &upstream{handle: func(w http.ResponseWriter, _ *http.Request, id json.RawMessage) {
		entered <- struct{}{}
		<-release
		reply(w, id, `{"content":[]}`)
	}}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	defer close(release)
	r := newBroker(t)
	r.add(definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL}, nil)
	tool := r.catalog()[0]
	done := make(chan error, maxConcurrent)
	for range maxConcurrent {
		go func() {
			_, err := r.invoke(tool, `{"item":"demo"}`, false)
			done <- err
		}()
	}
	for range maxConcurrent {
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("tool returned before its response: %v", err)
		}
	}
	if _, err := r.invoke(tool, `{"item":"demo"}`, false); err == nil || u.starts.Load() != 2 || u.calls.Load() != 8 {
		t.Fatalf("ninth call: %v, handshakes=%d calls=%d", err, u.starts.Load(), u.calls.Load())
	}
	// Release in-flight calls before closing the test server or the store.
	for range maxConcurrent {
		release <- struct{}{}
	}
	for range maxConcurrent {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

type manualDeadline struct {
	context.Context
	expired <-chan struct{}
}

func (d manualDeadline) Done() <-chan struct{} { return d.expired }

func (d manualDeadline) Err() error {
	select {
	case <-d.expired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestSourceCallFailureKeepsConcurrentPeer(t *testing.T) {
	for _, failure := range []string{"deadline", "limit"} {
		t.Run(failure, func(t *testing.T) {
			healthy := make(chan struct{})
			faulty := make(chan struct{})
			release := make(chan struct{})
			expire := make(chan struct{})
			var calls atomic.Int32
			u := &upstream{handle: func(w http.ResponseWriter, r *http.Request, id json.RawMessage) {
				switch calls.Add(1) {
				case 1:
					close(healthy)
					<-release
					reply(w, id, `{"content":[]}`)
				case 2:
					close(faulty)
					if failure == "deadline" {
						<-r.Context().Done()
					} else {
						reply(w, id, `{"content":[{"type":"text","text":"`+strings.Repeat("a", 1<<20+1)+`"}]}`)
					}
				default:
					reply(w, id, `{"content":[]}`)
				}
			}}
			srv := httptest.NewServer(http.HandlerFunc(u.serve))
			defer srv.Close()
			finish := sync.OnceFunc(func() { close(release) })
			defer finish()
			r := newBroker(t)
			r.add(definition{ID: "demo", Transport: streamableHTTP, URL: srv.URL}, nil)
			tool := r.catalog()[0]
			done := make(chan error, 1)
			go func() {
				_, err := r.invoke(tool, `{"item":"demo"}`, false)
				done <- err
			}()
			select {
			case <-healthy:
			case err := <-done:
				t.Fatalf("first call did not reach the upstream: %v", err)
			}
			failed := make(chan error, 1)
			go func() {
				ctx := manualDeadline{t.Context(), expire}
				_, err := r.broker.Invoke(ctx, tool, Call{Arguments: json.RawMessage(`{"item":"demo"}`)}, false)
				failed <- err
			}()
			if failure == "deadline" {
				select {
				case <-faulty:
				case err := <-failed:
					t.Fatalf("second call did not reach the upstream: %v", err)
				}
				close(expire)
			}
			if err := <-failed; err == nil {
				t.Fatal("failed call reported success")
			}
			finish()
			if err := <-done; err != nil {
				t.Fatalf("healthy peer failed: %v", err)
			}
			if _, err := r.invoke(tool, `{"item":"demo"}`, false); err != nil || u.starts.Load() != 2 {
				t.Fatalf("source did not reuse its live session: starts=%d err=%v", u.starts.Load(), err)
			}
		})
	}
}

func TestStdioSourceRefusesUnavailableSandbox(t *testing.T) {
	t.Parallel()
	r := newBroker(t)
	calls := 0
	r.broker.deps.Runner = runnerFunc(func(_ context.Context, l Launch) (io.ReadWriteCloser, error) {
		calls++
		if !slices.Equal(l.AllowedHosts, []string{"api.example.com"}) || len(l.Env) != 1 || l.Env["DEMO_MODE"] != "read" {
			t.Fatalf("runner grant: %+v", l)
		}
		return nil, errors.New("demo sandbox missing")
	})
	def := definition{ID: "demo", Transport: stdio, Command: []string{"/bin/demo"}, Env: map[string]string{"DEMO_MODE": "read"}, AllowedHosts: []string{"api.example.com"}}
	if out := r.settings("add", def, nil); out.IsError || calls != 0 {
		t.Fatalf("staging reached the runner: %+v", out)
	}
	if _, err := r.allow(nil); err == nil || !strings.Contains(i18n.English(err), "demo sandbox missing") || calls != 1 || len(r.catalog()) != 0 {
		t.Fatalf("unavailable sandbox: %v, starts=%d", err, calls)
	}
}

func TestSourceClosesAnIdleConnection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer server.Close()
		s := &source{users: 1, conn: &connection{client: mcpclient.NewStdio(client)}}
		s.release(time.Second)
		time.Sleep(time.Second)
		synctest.Wait()
		if s.conn != nil {
			t.Fatal("idle connection remained open")
		}
		if _, err := server.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("idle process connection: %v", err)
		}
	})
}

func TestSourceRejectsInterpreterInjectionEnvironment(t *testing.T) {
	for _, name := range []string{"NODE_OPTIONS", "PYTHONPATH", "PYTHONSTARTUP", "BASH_ENV", "ENV", "PERL5OPT", "RUBYOPT"} {
		for _, key := range []string{name, strings.ToLower(name)} {
			for _, secret := range []bool{false, true} {
				def := definition{ID: "demo", Transport: stdio, Command: []string{"/demo"}}
				if secret {
					def.SecretEnv = []string{key}
				} else {
					def.Env = map[string]string{key: "demo"}
				}
				if err := def.check(func(string) bool { return false }); err == nil {
					t.Errorf("accepted %s (secret=%t)", key, secret)
				}
			}
		}
	}
}
