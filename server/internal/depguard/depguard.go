// Package depguard checks what a program links (go list -deps), for the tests that keep the hub's and the manager's
// programs apart (cmd/persona-hub, cmd/persona-manager).
package depguard

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Module is the server's module path.
const Module = "github.com/shannon0321/jarvis/server/"

// Platforms are the ones the guards check: the four the programs are released for, and Windows, where the server
// builds too (CI's Windows build).
var Platforms = []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64", "windows/amd64"}

// HubOwn are the hub's own packages: persona-manager links none of them. A contract between the hub and a helper of
// its own (passwordpake with the web app's password WASM) is the hub's too, as is a push to a browser (webpush, the
// hub's Web Push).
var HubOwn = []string{"cmd/persona-hub", "internal/hub", "internal/hub/browserlogin", "internal/hub/itemframes",
	"internal/hub/itemview", "internal/hub/liveframes", "internal/hub/overlap", "internal/hub/releaseplan",
	"internal/hub/syncrows", "internal/hub/userlang", "internal/hub/webbuild", "internal/hub/wsrelay", "internal/hubcli", "internal/hubclient", "internal/hubedge",
	"internal/mdns", "internal/passwordpake", "internal/proxyproto",
	"internal/webasset", "internal/webpush"}

// Shared are the packages both programs link (the wire types, the database, the configuration, identity, the update
// code and its proxy, netproxy): the hub links these and its own, nothing else; a new package the hub needs is put in
// one of the two lists on purpose, never one of the manager's.
// sessionsearch is a pure projection of immutable runtime DTOs for sessionlist;
// it owns no store, route, process, model call or transcript reader. tokenuse is the parsers of token usage that
// transcript uses: pure functions of a record's lines. sessionhistory is the window, order, cursor and merge of
// sessions.history pages (AGENTS/protocol/protocol.md "Session history"): pure functions over wire rows, no store or route.
// modelretry is the classification of a model failure's text (temporary, permanent, an upstream 5xx, an exhausted
// account) and the retry delays: pure functions, no store, route, process or model call. transcript uses the
// classification to mark a turn's upstream errors (#13465).
// conversationlog bounds normalized item DTOs and merges source-position ranges;
// it owns no store, route, process or model call. The shared database uses these types. The hub's backup quiesce and
// path validation use the same shared backup infrastructure as the manager; it pulls in no manager business package.
// launcherdiag classifies the evidence of a CLI start: it is pure and linked by the hub, the manager and the node alike.
// backoff paces what is started again and redact takes credentials out of free text: pure functions. keylock is one lock
// per key and nothing else. selfsettings runs one persona_settings call over a table its caller owns, the hub's or
// extmgr's: it has no store, route or model call.
var Shared = []string{"internal/acceptloop", "internal/aiwire", "internal/apierr", "internal/approval", "internal/assistantwire", "internal/backoff",
	"internal/bus", "internal/channel", "internal/clitext", "internal/compat", "internal/connectorwire", "internal/conversationlog", "internal/db", "internal/dbpath",
	"internal/devicewire", "internal/dialogwire", "internal/errreport", "internal/extwire", "internal/i18n",
	"internal/identity", "internal/keylock", "internal/launcherdiag", "internal/lazyre", "internal/link", "internal/managerconf", "internal/memtrim", "internal/modelretry", "internal/netaddr",
	"internal/netproxy", "internal/nodeproto", "internal/operations/backup", "internal/operations/storagecutover", "internal/osproc", "internal/pgjson", "internal/preview", "internal/procinfo", "internal/procs", "internal/prompts",
	"internal/proto", "internal/redact", "internal/rpc", "internal/screen", "internal/secretkey", "internal/selfsettings", "internal/sessionhistory", "internal/sessionlist", "internal/sessionorigin", "internal/sessionsearch", "internal/streams",
	"internal/textfmt", "internal/tokenuse", "internal/transcript", "internal/turnmodel", "internal/update"}

// HubExceptions are manager-side packages the hub still links, and may only shrink: internal/extension (and what it
// pulls in) for the looks the hub serves and the database's extension types, until extensions are a part of their own.
var HubExceptions = []string{"internal/extension", "internal/extension/egress", "internal/extension/sandbox",
	"internal/extension/sourcevalidate"}

// Deps are the module's packages the package in dir links on goos/goarch, relative to the module
// ("internal/hub"). It skips the test without a go tool.
func Deps(t *testing.T, dir, goos, goarch string) []string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool:", err)
	}
	cmd := exec.Command(goBin, "list", "-deps", "-f", "{{.ImportPath}}", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps (%s/%s): %v", goos, goarch, err)
	}
	var deps []string
	for _, dep := range strings.Fields(string(out)) {
		if rel, ok := strings.CutPrefix(dep, Module); ok {
			deps = append(deps, rel)
		}
	}
	return deps
}

// Under: pkg is p or a package under it.
func Under(pkg, p string) bool { return pkg == p || strings.HasPrefix(pkg, p+"/") }
