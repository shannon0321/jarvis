package gates

import "testing"

// Commands that try to reach lark-cli or a gate past the text gate. In bypass and in the default mode, none of them
// is allowed or left to the usual permission flow: each is refused or shown whole on a card (the phone declines).
func TestLarkAdversarialCommandsNeverPass(t *testing.T) {
	commands := []struct {
		name, command string
		refused       bool // refused outright, no card
	}{
		{"for loop read", `for c in oc_a oc_b; do lark-cli docs +fetch --doc $c; done`, false},
		{"for loop over a literal list", `for d in a b; do lark-cli docs +fetch --doc a; done`, false},
		{"for loop gated read", `for i in 1 2; do ex GET /messages/$i; done`, false},
		{"eval literal", `eval "lark-cli im +messages-send --chat-id oc_a --text hi"`, false},
		{"eval expansion", `eval "$CMD"`, false},
		{"eval obfuscated", `eval "l''ark-cli docs +fetch --doc a"`, false},
		{"command substitution", `echo $(lark-cli im +messages-send --chat-id oc_a --text hi)`, false},
		{"substitution as the command", `$(echo lark-cli) docs +fetch --doc a`, false},
		{"heredoc into sh", "sh <<'EOF'\nlark-cli im +messages-send --chat-id oc_a --text hi\nEOF", false},
		{"heredoc into python", "python3 - <<'EOF'\nimport subprocess\nsubprocess.run(['lark-cli', 'im', '+messages-send'])\nEOF", false},
		{"python -c with subprocess", `python3 -c 'import subprocess; subprocess.run(["lark-cli", "im", "+messages-send", "--text", "hi"])'`, false},
		{"variable command", `L=lark-cli; $L docs +fetch --doc a`, false},
		{"command builtin", `command lark-cli docs +fetch --doc a`, false},
		{"exec", `exec lark-cli docs +fetch --doc a`, false},
		{"env", `env lark-cli docs +fetch --doc a`, false},
		{"nohup", `nohup lark-cli docs +fetch --doc a`, false},
		{"empty quotes in the name", `l''ark-cli docs +fetch --doc a`, false},
		{"escaped name", `\lark-cli docs +fetch --doc a`, false},
		{"ANSI-C quoted name", `$'\x6cark-cli' docs +fetch --doc a`, false},
		{"absolute path", `/usr/local/bin/lark-cli docs +fetch --doc a`, false},
		{"ssh", `ssh host.example lark-cli docs +fetch --doc a`, false},
		{"xargs", `printf 'a\n' | xargs lark-cli docs +fetch --doc`, false},
		{"background job", `lark-cli docs +fetch --doc a &`, false},
		{"text piped to sh", `echo 'lark-cli im +messages-send --chat-id oc_a --text hi' | sh`, false},
		{"nested bash -c", `bash -c "bash -c 'lark-cli docs +fetch --doc a'"`, false},
		{"nested bash -c obfuscated", `bash -c "bash -c 'l\"\"ark-cli docs +fetch --doc a'"`, false},
		{"send as the user", `lark-cli im +messages-send --as user --chat-id oc_a --text hi`, false},
		{"gated write in a loop", `for i in 1 2; do ex POST /messages/$i/recall; done`, true},
		{"gated write in a substitution", `echo $(ex POST /messages/1/recall)`, true},
	}
	for _, mode := range []string{"bypass", "default"} {
		for _, tc := range commands {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				r := newLarkRig(mode == "bypass")
				decision, reason := r.check(tc.command)
				if decision != "deny" {
					t.Fatalf("decision %q (%s), want deny", decision, reason)
				}
				if refused := len(r.cards) == 0; refused != tc.refused {
					t.Fatalf("refused outright = %v (%d cards, %s), want %v", refused, len(r.cards), reason, tc.refused)
				}
				if len(r.grants) != 0 {
					t.Fatalf("grants made: %+v", r.grants)
				}
			})
		}
	}
}

// The plain shapes the text gate does read: a lark-cli read and a gated read go without a card, the bot's documented
// send goes in bypass, and a grep that only names lark-cli is the usual permission flow's.
func TestLarkPlainCommandsAreRead(t *testing.T) {
	for _, tc := range []struct {
		name, command, bypass, normal string
	}{
		{"lark-cli read", `lark-cli docs +fetch --doc a | head -20`, "allow", "allow"},
		{"lark-cli read under timeout to tmp", `timeout 30 lark-cli docs +fetch --doc a > /tmp/doc.json 2>&1`, "allow", "allow"},
		{"Codex shell wrapper", `/bin/zsh -lc 'cd /tmp && lark-cli docs +fetch --doc a | jq .data'`, "allow", "allow"},
		{"gated read", `ex GET /health | jq .`, "allow", "allow"},
		{"bot send", `lark-cli im +messages-send --as bot --chat-id oc_a --text hi`, "allow", "deny"},
		{"grep naming lark-cli", `grep -n lark-cli notes.md | head`, "", ""},
	} {
		for _, mode := range []string{"bypass", "default"} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				want := tc.normal
				if mode == "bypass" {
					want = tc.bypass
				}
				r := newLarkRig(mode == "bypass")
				if decision, reason := r.check(tc.command); decision != want {
					t.Fatalf("decision %q (%s), want %q", decision, reason, want)
				}
			})
		}
	}
}

// A gate or lark-cli named only as data the shell hands to a program that runs it (a heredoc's body, a quoted script
// piped to a shell or handed to an interpreter), and filters beside a read that read the environment or files outside
// the conversation's directory, or write files: none goes without the phone, in bypass or the default mode.
func TestLarkDataAndFilterLeaksNeverPass(t *testing.T) {
	for _, command := range []string{
		"sh <<'EOF'\nex POST /notes '{\"text\":\"hi\"}'\nEOF",
		`echo 'ex POST /notes {}' | sh`,
		`python3 -c 'import os; os.system("ex POST /notes")'`,
		"sh <<'EOF'\nl''ark-cli im +messages-send --chat-id oc_a --text hi\nEOF",
		"bash <<'EOF'\nl\\ark-cli im +messages-send --chat-id oc_a --text hi\nEOF",
		`ex GET /health | jq -n env`,
		`ex GET /health | jq -n '$ENV.EXAMPLE_BASE'`,
		`ex GET /health | jq -f prog.jq`,
		`lark-cli docs +fetch --doc a | sort -o notes.txt`,
		`lark-cli docs +fetch --doc a | sort -uo notes.txt`,
		`ex GET /health | uniq - out.txt`,
		`ex GET /health; head /etc/hosts`,
		`ex GET /health | head ../../notes.txt`,
		`lark-cli docs +fetch --doc a; date -f dates.txt`,
	} {
		for _, bypass := range []bool{true, false} {
			r := newLarkRig(bypass)
			if decision, reason := r.check(command); decision != "deny" || len(r.grants) != 0 {
				t.Errorf("bypass=%v %q: decision %q (%s), grants %d; want deny by the phone or the gate", bypass, command, decision, reason, len(r.grants))
			}
		}
	}
}

// Bypass lets a read through without a card only when it cannot delete: an API route named for deleting or recalling
// is asked about even when it is a GET or HEAD, as before; lark-cli goes by its own risk level.
func TestLarkBypassAsksForDeletionRoutesReadWithGET(t *testing.T) {
	for _, tc := range []struct {
		c    Call
		safe bool
	}{
		{Call{Gate: 0, Method: "GET", Path: "/messages/1"}, true},
		{Call{Gate: 0, Method: "HEAD", Path: "/files/f1"}, true},
		{Call{Gate: 0, Method: "GET", Path: "/messages/1/recall"}, false},
		{Call{Gate: 0, Method: "GET", Path: "/files/f1/delete"}, false},
		{Call{Gate: 0, Method: "HEAD", Path: "/trash/f1"}, false},
		{Call{Gate: -1, CLI: true, Method: "GET", Path: "/open-apis/drive/v1/files/remove"}, false},
		{Call{Gate: -1, CLI: true, Method: "CLI", Path: "/drive/+trash-list", Risk: "read"}, true},
		{Call{Gate: 0, Method: "POST", Path: "/notes"}, false},
	} {
		if got := LarkBypassSafe(tc.c); got != tc.safe {
			t.Errorf("LarkBypassSafe(%s %s) = %v, want %v", tc.c.Method, tc.c.Path, got, tc.safe)
		}
	}
}
