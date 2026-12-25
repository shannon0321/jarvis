package node

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The read shapes the assistant was refused as Lark writes (#11193), as it wrote them: a timeout wrapper, output piped
// or redirected to a local file, and for loops that print `$?`. lark-cli's risk lookup gets no answer for
// `calendar +agenda` and `im +chat-messages-list` here (the test node's lark-cli does not exist), and a command's name
// does not make it a read: only a plain command whose lark-cli reported a read (`docs +fetch`) goes without a card. A
// loop or `$?` beside a call keeps it unread, so the command is asked about whole.
var larkReadFallbackReads = []struct {
	name, command string
	cards         int
}{
	{"docs fetch piped", `timeout 60 lark-cli docs +fetch --as user --doc "https://example.larksuite.com/docx/AAA" 2>&1 | head -c 60000`, 0},
	{"docs fetch to file", `timeout 60 lark-cli docs +fetch --as user --doc "https://example.larksuite.com/docx/AAA" > /tmp/prd.txt 2>&1; wc -c /tmp/prd.txt`, 0},
	{"docs fetch with exit status", `timeout 60 lark-cli docs +fetch --as user --doc "https://example.larksuite.com/docx/AAA" > /tmp/prd.txt 2>&1; echo exit=$?; wc -c /tmp/prd.txt`, 1},
	{"api GET loop with exit status", `for d in AAA BBB; do lark-cli api GET /open-apis/docx/v1/documents/$d/raw_content --as user > doc_$d.json 2>&1; echo "$d exit=$?"; wc -c doc_$d.json; head -c 200 doc_$d.json; echo; done`, 1},
	{"api GET loop braced exit status", `for d in AAA BBB; do lark-cli api GET /open-apis/docx/v1/documents/$d/raw_content --as user > doc_$d.json; echo "${d} ${?}"; done`, 1},
	{"calendar agenda piped", `timeout 30 lark-cli calendar +agenda --start 2026-11-16T00:00:00+08:00 --end 2026-11-16T23:59:59+08:00 2>&1 | head -100`, 1},
	{"calendar agenda after cd", `cd /tmp; timeout 60 lark-cli calendar +agenda --start 2026-11-12 --end 2026-11-18 2>&1 | head -150`, 1},
	{"chat messages loop into jq", `for c in oc_1 oc_2; do echo "=== $c"; lark-cli im +chat-messages-list --as user --chat-id $c --start 2026-11-17T14:00:00+08:00 --order desc --page-size 15 --format json 2>&1 | jq -r 'if .ok then ((.data.items // [])[] | [.create_time] | @tsv) else .error.message end'; done`, 1},
	{"task list shortcut", `lark-cli task +get-my-tasks --as user | head -50`, 1},
	{"generated list method", `lark-cli calendar events list --params '{"calendar_id":"primary"}' 2>&1 | head`, 1},
}

// Writes ask in every mode, also when lark-cli gives no risk level and inside the loops the reads above use: bypass
// lets through only reads and the bot's message shortcuts, so an ordinary write lark-cli reports as one
// (`docs +create`) asks too.
var larkReadFallbackWrites = []struct{ name, command string }{
	{"message send", `lark-cli im +messages-send --as user --chat-id oc_1 --text hi`},
	{"message reply", `timeout 30 lark-cli im +messages-reply --message-id om_1 --text ok 2>&1 | head`},
	{"reaction", `lark-cli im +reactions-create --message-id om_1 --emoji THUMBSUP`},
	{"document create", `lark-cli docs +create --title notes --markdown hi > /tmp/out.txt 2>&1; echo exit=$?`},
	{"plain document create", `lark-cli docs +create --title notes --markdown hi`},
	{"document update of unknown risk", `lark-cli docs +update --doc AAA --markdown hi`},
	{"api POST", `lark-cli api POST /open-apis/im/v1/messages --data '{"receive_id":"oc_1"}' --as user`},
	{"api DELETE in loop with exit status", `for m in om_1 om_2; do lark-cli api DELETE /open-apis/im/v1/messages/$m; echo "$m exit=$?"; done`},
	{"send in loop with exit status", `for c in oc_1 oc_2; do lark-cli im +messages-send --chat-id $c --text hi; echo "exit=$?"; done`},
	{"exit status in a path", `for d in AAA; do lark-cli api GET /open-apis/docx/v1/documents/$d$?/raw_content; done`},
}

func TestLarkReadFallbackBypass(t *testing.T) {
	for _, tc := range larkReadFallbackReads {
		t.Run("read/"+tc.name, func(t *testing.T) { assertAssistantBypassClassification(t, tc.command, tc.cards) })
	}
	for _, tc := range larkReadFallbackWrites {
		t.Run("write/"+tc.name, func(t *testing.T) { assertAssistantBypassClassification(t, tc.command, 1) })
	}
}

// Outside bypassPermissions the same: a reported read in a plain command runs without a card, everything else asks.
func TestLarkReadFallbackDefaultMode(t *testing.T) {
	check := func(t *testing.T, command string, wantCard bool) {
		t.Helper()
		n := codexTestNode(t)
		fh := withFakeHub(t, n)
		cwd := t.TempDir()
		p, c, _ := newFakeCodex(t, n, cwd)
		p.id, c.threadID = testThread, testThread
		n.procs[testThread] = p
		n.larkCfg, n.larkCfgAt = olCfg(), time.Now().Add(time.Hour)
		n.larkCfg.CLI = &proto.LarkCLI{Bin: "/nonexistent/lark-cli"}
		n.larkRisks = map[string]string{"\x00docs +fetch": "read", "\x00docs +create": "write"}
		n.noteModes(testThread, "default", "")
		fh.answer = func(proto.Interaction) proto.Resolution { no := false; return proto.Resolution{Allow: &no} }
		raw, _ := json.Marshal(map[string]string{"command": command})
		out, err := n.larkGate(context.Background(), hookInput{SessionID: testThread, Cwd: cwd, ToolInput: raw}, proto.Interaction{SessionID: testThread, ExpiresAt: time.Now().Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		decision := ""
		if out != nil {
			decision, _ = out.(map[string]any)["hookSpecificOutput"].(map[string]any)["permissionDecision"].(string)
		}
		if cards := len(fh.interactions()); (cards > 0) != wantCard || wantCard != (decision == "deny") {
			t.Fatalf("decision=%q cards=%d; want card=%v", decision, cards, wantCard)
		}
	}
	for _, tc := range larkReadFallbackReads {
		t.Run("read/"+tc.name, func(t *testing.T) { check(t, tc.command, tc.cards > 0) })
	}
	for _, tc := range larkReadFallbackWrites {
		t.Run("write/"+tc.name, func(t *testing.T) { check(t, tc.command, true) })
	}
}

// A command's name does not make it a read: what lark-cli reports is its risk, and none reported is a write to confirm.
func TestLarkCLINameMakesNoRead(t *testing.T) {
	v := classifyLark(`lark-cli calendar +agenda --start 2026-11-16`, nil, "", func([]string) string { return "write" })
	if len(v.calls) != 1 || v.calls[0].Risk != "write" || !v.cliWrite {
		t.Fatalf("verdict = %+v", v)
	}
	v = classifyLark(`lark-cli calendar +agenda --start 2026-11-16`, nil, "", func([]string) string { return "" })
	if len(v.calls) != 1 || v.calls[0].Risk != "" || !v.cliWrite || larkDecision(proto.AssistantLark{}, v.calls[0]) != "confirm" {
		t.Fatalf("verdict = %+v", v)
	}
}
