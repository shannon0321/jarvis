package node

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What /read asked the assistant to run (#11803): read a group as the user and download its images and files into a
// directory of their own. lark-cli rates the resource download "Risk: write" (it writes a local file), so the gate reads
// it as a read when --output names a plain file in lark-im-resources/ (larkCLISafeDownload). Ids are placeholders. Only a
// plain command is read: a lone download goes without a card, while mkdir, a ~ path or a subshell around the calls
// keeps them unread, and the command asks whole.
var larkReadGroupCommands = []struct {
	name, command string
	cards         int
}{
	{"list after cd", `mkdir -p ~/.persona/lark-read/om_1 && cd ~/.persona/lark-read/om_1 && lark-cli im +chat-messages-list --chat-id oc_1 --page-size 40 --no-reactions`, 1},
	{"a range, to a file", `mkdir -p ~/.persona/lark-read/om_1 && cd ~/.persona/lark-read/om_1 && lark-cli im +chat-messages-list --chat-id oc_1 --start 2026-11-18T00:00:00+08:00 --order asc --page-all --page-limit 10 --page-size 50 --no-reactions > messages.json`, 1},
	{"a topic's messages", `cd ~/.persona/lark-read/om_1 && lark-cli im +threads-messages-list --thread omt_1 --page-size 50 --no-reactions`, 1},
	{"one image", `cd ~/.persona/lark-read/om_1 && lark-cli im +messages-resources-download --message-id om_2 --file-key img_v3_x --type image --output lark-im-resources/img_v3_x`, 1},
	{"one image after a literal cd", `cd /home/me/.persona/lark-read/om_1 && lark-cli im +messages-resources-download --message-id om_2 --file-key img_v3_x --type image --output lark-im-resources/img_v3_x`, 0},
	{"one file", `lark-cli im +messages-resources-download --message-id om_3 --file-key file_v3_y --type file --output=lark-im-resources/file_v3_y`, 0},
}

// The download's own risk, as lark-cli 1.0.91 prints it ("write", or none when it cannot be asked): a read for the gate
// only when --output names a plain file in lark-im-resources/. lark-cli overwrites an existing file and takes a dotfile
// name, and without --output the file is named by the sender, so anything else stays a write; a high-risk rating too.
func TestLarkCLIResourceDownloadIsRead(t *testing.T) {
	const dl = `lark-cli im +messages-resources-download --message-id om_1 --file-key img_v3_x --type image`
	for _, risk := range []string{"write", ""} {
		for _, out := range []string{" --output lark-im-resources/img_v3_x.jpg", " --output=lark-im-resources/a-b_c.v2.png",
			" --output lark-im-resources/x.png --as user --format json --json", " -q .ok --output lark-im-resources/x.png"} {
			v := classifyLark(dl+out, nil, "", func([]string) string { return risk })
			if len(v.calls) != 1 || v.calls[0].Risk != "read" || v.cliWrite {
				t.Fatalf("risk %q, %q: verdict = %+v", risk, out, v)
			}
		}
		for _, out := range []string{"", " --output img.png", " --output .zshrc", " --output lark-im-resources/.zshrc",
			" --output lark-im-resources/../.zshrc", " --output lark-im-resources/a/b.png", " --output ../lark-im-resources/x.png",
			" --output lark-im-resources/", " --output lark-im-resources/x.png --output .bashrc", " --output lark-im-resources/x.png --output",
			// Every --output must be safe, not only the one pflag keeps.
			" --output x.png --output lark-im-resources/x.png", " --output=.zshrc --output lark-im-resources/x.png",
			// lark-cli 1.0.91 has no -o here and rejects it, but a word the gate cannot prove safe keeps the download a write.
			" --output lark-im-resources/safe -o /home/me/.zshrc", " --output lark-im-resources/safe -o=.zshrc",
			" --output lark-im-resources/safe -o.zshrc", " -o .zshrc --output lark-im-resources/safe",
			" --output lark-im-resources/safe --outpu .zshrc", " --output lark-im-resources/safe --output-dir .",
			" --output lark-im-resources/safe -- .zshrc", " --output lark-im-resources/safe stray",
			" --output lark-im-resources/safe -qo .zshrc", " --output lark-im-resources/safe --unknown x"} {
			v := classifyLark(dl+out, nil, "", func([]string) string { return risk })
			if len(v.calls) != 1 || v.calls[0].Risk == "read" || !v.cliWrite {
				t.Fatalf("risk %q, %q: verdict = %+v, want a write", risk, out, v)
			}
		}
	}
	v := classifyLark(dl+" --output lark-im-resources/x.png", nil, "", func([]string) string { return "high-risk-write" })
	if len(v.calls) != 1 || v.calls[0].Risk != "high-risk-write" {
		t.Fatalf("a high-risk rating: verdict = %+v", v)
	}
	// Other downloads and the writes next to it stay writes.
	for _, cmd := range []string{
		`lark-cli drive +download --file-token AAA --output lark-im-resources/x`,
		`lark-cli im +messages-send --chat-id oc_1 --text hi`,
		`lark-cli im +messages-resources-upload --file a.png`,
	} {
		v := classifyLark(cmd, nil, "", func([]string) string { return "write" })
		if len(v.calls) != 1 || v.calls[0].Risk != "write" || !v.cliWrite {
			t.Fatalf("%s: verdict = %+v", cmd, v)
		}
	}
}

// In the assistant's bypass mode.
func TestLarkReadGroupCommandsBypass(t *testing.T) {
	for _, tc := range larkReadGroupCommands {
		t.Run(tc.name, func(t *testing.T) { assertAssistantBypassClassification(t, tc.command, tc.cards) })
	}
}

// Outside bypass, with lark-cli rating the download a write and the listings reads: the same.
func TestLarkReadGroupCommandsDefaultMode(t *testing.T) {
	for _, tc := range larkReadGroupCommands {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			fh := withFakeHub(t, n)
			cwd := t.TempDir()
			p, c, _ := newFakeCodex(t, n, cwd)
			p.id, c.threadID = testThread, testThread
			n.procs[testThread] = p
			n.larkCfg, n.larkCfgAt = olCfg(), time.Now().Add(time.Hour)
			n.larkCfg.CLI = &proto.LarkCLI{Bin: "/nonexistent/lark-cli"}
			n.larkRisks = map[string]string{"\x00im +messages-resources-download": "write", "\x00im +chat-messages-list": "read",
				"\x00im +threads-messages-list": "read"}
			n.noteModes(testThread, "default", "")
			fh.answer = func(proto.Interaction) proto.Resolution { no := false; return proto.Resolution{Allow: &no} }
			raw, _ := json.Marshal(map[string]string{"command": tc.command})
			out, err := n.larkGate(context.Background(), hookInput{SessionID: testThread, Cwd: cwd, ToolInput: raw}, proto.Interaction{SessionID: testThread, ExpiresAt: time.Now().Add(time.Minute)})
			if err != nil {
				t.Fatal(err)
			}
			decision := ""
			if out != nil {
				decision, _ = out.(map[string]any)["hookSpecificOutput"].(map[string]any)["permissionDecision"].(string)
			}
			if cards := len(fh.interactions()); cards != tc.cards || (decision == "deny") != (tc.cards > 0) {
				t.Fatalf("decision=%q cards=%d; want %d", decision, cards, tc.cards)
			}
		})
	}
}
