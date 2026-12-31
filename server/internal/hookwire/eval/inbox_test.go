package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// inboxRule is an InboxReceived rule of id whose match and handler are written as given.
func inboxRule(id, match, handler string) string {
	return fmt.Sprintf(`{"id":%q,"event":"InboxReceived","match":%s,"handler":%s}`, id, match, handler)
}

func filing(payload string) string {
	return `{"type":"declarative","action":"transform_payload","transform_payload":` + payload + `}`
}

const fromGitHub = `{"sources":["github"]}`

func TestInboxObserveRejectsUnsafeDefinitions(t *testing.T) {
	t.Parallel()
	const base = `{"id":"demo","event":"InboxReceived","mode":"observe","match":{"sources":["example"]},
		"handler":{"type":"agent","target":{"kind":"main"}}}`
	for _, invalid := range []string{
		strings.Replace(base, `"main"`, `"session"`, 1),
		strings.Replace(base, `"main"`, `"channel"`, 1),
		strings.Replace(base, `"main"`, `"main","channel_id":"example"`, 1),
		strings.Replace(base, `"sources":["example"]`, `"title_regex":"example"`, 1),
		strings.Replace(base, `"sources":["example"]`, `"sources":[]`, 1),
		strings.Replace(base, `"handler":`, `"coalesce":{"by":"rule","window_ms":1000,"cron":"0 9 * * *"},"handler":`, 1),
		strings.Replace(base, `"handler":`, `"coalesce":{"by":"rule","window_ms":1000,"max_batch":21},"handler":`, 1),
		strings.Replace(base, `"handler":`, `"coalesce":{"by":"rule","window_ms":0,"cron":"0 9 * * *"},"handler":`, 1),
		strings.Replace(base, `"type":"agent","target":{"kind":"main"}`, `"type":"command","command":["./hook"]`, 1),
		strings.Replace(base, `"type":"agent","target":{"kind":"main"}`, `"type":"http","url":"https://demo@example.com/hook"`, 1),
		strings.Replace(base, `"type":"agent","target":{"kind":"main"}`, `"type":"http","url":"https://example.com/hook","secret_ref":"missing"`, 1),
	} {
		if _, err := CheckRule(json.RawMessage(invalid)); err == nil {
			t.Errorf("approval accepted %s", invalid)
		}
		if _, _, err := DecodeRule(json.RawMessage(invalid)); err == nil {
			t.Errorf("loader accepted %s", invalid)
		}
	}
	if _, err := CheckRule(json.RawMessage(base)); err != nil {
		t.Fatal(err)
	}
}

// An InboxReceived rule decides on an item's way in, so it is declarative and names what it takes; the other events
// take no Inbox key, which an older computer would drop. Both the approval path and the files' path refuse.
func TestInboxRulesAreStrictlyRead(t *testing.T) {
	t.Parallel()
	refused := map[string]string{
		"all day across alternatives": inboxRule("a", `{"any":[{"time_windows":["00:00-08:00"]},{"time_windows":["08:00-00:00"]}]}`, filing(`{"archive":true}`)),
		"all day":                     inboxRule("a", `{"time_windows":["00:00-12:00","12:00-00:00"]}`, filing(`{"archive":true}`)),
		"all tiers":                   inboxRule("a", `{"tiers":["action","fyi","noise"]}`, filing(`{"archive":true}`)),
		"a command":                   inboxRule("a", fromGitHub, `{"type":"command","command":["/usr/local/bin/x"]}`),
		"a webhook":                   inboxRule("a", fromGitHub, `{"type":"http","url":"https://example.com/hook"}`),
		"an extension":                inboxRule("a", fromGitHub, `{"type":"extension","extension_id":"demo"}`),
		"no handler type":             inboxRule("a", fromGitHub, `{"action":"pass"}`),
		"a command beside":            inboxRule("a", fromGitHub, `{"type":"declarative","action":"pass","command":["/x"]}`),
		"observe mode":                `{"id":"a","event":"InboxReceived","mode":"observe","match":` + fromGitHub + `,"handler":{"type":"declarative","action":"pass"}}`,
		"a deny":                      inboxRule("a", fromGitHub, `{"type":"declarative","action":"deny"}`),
		"added text":                  inboxRule("a", fromGitHub, `{"type":"declarative","action":"pass","inject_context":[{"text":"x"}]}`),
		"a pass that transforms":      inboxRule("a", fromGitHub, `{"type":"declarative","action":"pass","transform_payload":{"archive":true}}`),
		"a transform of nothing":      inboxRule("a", fromGitHub, `{"type":"declarative","action":"transform_payload"}`),
		"a transform of an array":     inboxRule("a", fromGitHub, filing(`[true]`)),
		"an unknown key":              inboxRule("a", fromGitHub, filing(`{"archive":true,"drop":true}`)),
		"a key in capitals":           inboxRule("a", fromGitHub, filing(`{"Archive":true}`)),
		"archive as text":             inboxRule("a", fromGitHub, filing(`{"archive":"yes"}`)),
		"an unknown tier":             inboxRule("a", fromGitHub, filing(`{"tier":"urgent"}`)),
		"an empty tier":               inboxRule("a", fromGitHub, filing(`{"tier":""}`)),
		"a number as note":            inboxRule("a", fromGitHub, filing(`{"note":1}`)),
		"no match":                    `{"id":"a","event":"InboxReceived","handler":` + filing(`{"archive":true}`) + `}`,
		"an empty match":              inboxRule("a", `{}`, filing(`{"archive":true}`)),
		"an empty list":               inboxRule("a", `{"sources":[]}`, filing(`{"archive":true}`)),
		"a regex of everything":       inboxRule("a", `{"title_regex":".*"}`, filing(`{"archive":true}`)),
		"an empty text regex":         inboxRule("a", `{"text_regex":""}`, filing(`{"archive":true}`)),
		"an any of everything":        inboxRule("a", `{"any":[{}]}`, filing(`{"archive":true}`)),
		"an any with one open":        inboxRule("a", `{"any":[{"sources":["github"]},{}]}`, filing(`{"archive":true}`)),
		"a tool key":                  inboxRule("a", `{"sources":["github"],"roles":["main"]}`, filing(`{"archive":true}`)),
		"a tool key in a branch":      inboxRule("a", `{"sources":["github"],"any":[{"tool_names":["Bash"]}]}`, filing(`{"archive":true}`)),
		"an unknown match key":        inboxRule("a", `{"sources":["github"],"labels":["x"]}`, filing(`{"archive":true}`)),
		"a bad regex":                 inboxRule("a", `{"title_regex":"("}`, filing(`{"archive":true}`)),
		"no id":                       inboxRule("", fromGitHub, filing(`{"archive":true}`)),
		"a builtin id":                inboxRule("builtin/mine", fromGitHub, filing(`{"archive":true}`)),
		"a changed builtin":           inboxRule("builtin/fold-dependabot", fromGitHub, filing(`{"archive":true}`)),
	}
	for _, key := range []string{`"sources":["github"]`, `"adapter_ids":["a"]`, `"channel_kinds":["email"]`,
		`"conversations":["c"]`, `"senders":["s"]`, `"addressed_to":["owner"]`, `"kinds":["k"]`, `"title_regex":"x"`,
		`"text_regex":"x"`, `"any":[{"sources":["github"]}]`} {
		refused["on a tool call: "+key] = `{"id":"a","event":"PreToolCall","match":{` + key + `},"handler":{"type":"declarative","action":"deny"}}`
		refused["on the manager's events: "+key] = `{"id":"a","event":"TaskPlanned","match":{` + key + `},"handler":{"type":"declarative","action":"deny"}}`
	}
	for name, raw := range refused {
		if _, err := CheckRule(json.RawMessage(raw)); err == nil {
			t.Errorf("%s: CheckRule took %s", name, raw)
		}
		dir := t.TempDir()
		write(t, dir, `{"version":1,"hooks":[`+raw+`]}`)
		e := compiled(Dependencies{ConfigDir: dir, Logf: t.Logf})
		if got := e.Snapshot(); len(got) != 0 && name != "a bad regex" { // the compiler refuses that one
			t.Errorf("%s: the files' path took %s", name, raw)
		}
		if decision, rule := e.InboxGate(received(`{"source":"github","title":"x"}`), nil); rule != "" || decision.Action != hookwire.Pass {
			t.Errorf("%s: %s decided %s %s", name, raw, rule, decision.TransformPayload)
		}
	}
	for name, raw := range map[string]string{
		"an archive":         inboxRule("a", fromGitHub, filing(`{"archive":true,"tier":"noise","note":"bumps"}`)),
		"a pass":             inboxRule("a", fromGitHub, `{"type":"declarative","action":"pass"}`),
		"a title regex":      inboxRule("a", `{"title_regex":"^\\[Dependabot\\]"}`, filing(`{"tier":"fyi"}`)),
		"an any of two":      inboxRule("a", `{"any":[{"sources":["github"]},{"senders":["bot"]}]}`, filing(`{"archive":true}`)),
		"every inbox key":    inboxRule("a", `{"sources":["lark"],"adapter_ids":["x"],"channel_kinds":["im_group"],"conversations":["c"],"senders":["s"],"addressed_to":["owner"],"kinds":["k"],"title_regex":"t","text_regex":"b"}`, filing(`{"note":"n"}`)),
		"the builtin, off":   string(templateJSON(t, nil)),
		"the builtin, on":    string(templateJSON(t, new(true))),
		"gate mode, written": `{"id":"a","event":"InboxReceived","mode":"gate","enabled":false,"match":` + fromGitHub + `,"handler":{"type":"declarative","action":"pass"}}`,
	} {
		if _, err := CheckRule(json.RawMessage(raw)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, _, err := DecodeRule(json.RawMessage(raw)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The errors name the keys that work, and a built-in's id is InboxReceived's alone.
func TestInboxRuleErrorsNameWhatWorks(t *testing.T) {
	t.Parallel()
	_, err := CheckRule(json.RawMessage(inboxRule("a", `{"sources":["github"],"roles":["main"]}`, filing(`{"archive":true}`))))
	if err == nil || !strings.Contains(err.Error(), "match.roles is not a key of InboxReceived, whose keys are "+inboxKeys+" and any") {
		t.Fatalf("a tool key: %v", err)
	}
	_, err = CheckRule(json.RawMessage(`{"id":"builtin/fold-dependabot","event":"PreToolCall","handler":{"type":"declarative","action":"deny"}}`))
	if err == nil || !strings.Contains(err.Error(), `id "builtin/fold-dependabot"`) {
		t.Fatalf("a built-in's id on a tool call: %v", err)
	}
}

// One rule that says too much is off with a diagnostic; the file's other rules run.
func TestABadInboxRuleDisablesItselfAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, `{"version":1,"hooks":[`+
		inboxRule("misspelled", `{"sources":["github"],"titel_regex":"x"}`, filing(`{"archive":true}`))+`,`+
		inboxRule("good", `{"sources":["lark"]}`, filing(`{"archive":true}`))+`]}`)
	var logged []string
	e := compiled(Dependencies{ConfigDir: dir, Logf: func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }})
	if _, rule := e.InboxGate(received(`{"source":"github","title":"x"}`), nil); rule != "" {
		t.Fatalf("the misspelled rule ran: %s", rule)
	}
	if _, rule := e.InboxGate(received(`{"source":"lark","title":"x"}`), nil); rule != "good" {
		t.Fatalf("the good rule did not run: %q", rule)
	}
	if !slices.ContainsFunc(logged, func(line string) bool {
		return strings.Contains(line, "misspelled") && strings.Contains(line, "titel_regex")
	}) {
		t.Fatalf("no diagnostic: %q", logged)
	}
}

// The gate reads what was compiled and nothing else: no handler runs, no file and no store is read, whatever moved.
func TestInboxGateReadsNoFileAndNoStore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, `{"version":1,"hooks":[`+inboxRule("cmd", fromGitHub, `{"type":"command","command":["/usr/local/bin/x"]}`)+`,`+
		`{"id":"file","event":"InboxReceived","priority":-1,"match":`+fromGitHub+`,"handler":`+filing(`{"tier":"fyi"}`)+`}]}`)
	ran := &commands{}
	store := &memory{rules: []Stored{{Rule: mustCheck(t, inboxRule("stored", fromGitHub, filing(`{"archive":true}`))), Revision: 1}}}
	e := New(Dependencies{ConfigDir: dir, Commands: ran, Store: store, Logf: t.Logf,
		Rules: func(context.Context, hookwire.Invocation) []hookwire.RuleConfig {
			t.Error("an extension was asked")
			return nil
		}})
	// Before a Refresh nothing is compiled: the gate reads nothing and decides nothing.
	if _, rule := e.InboxGate(received(`{"source":"github","title":"x"}`), nil); rule != "" || store.reads != 0 {
		t.Fatalf("before a Refresh: %q after %d reads", rule, store.reads)
	}
	e.Refresh()
	reads := store.reads
	if err := os.Remove(filepath.Join(dir, "rules.json")); err != nil {
		t.Fatal(err)
	}
	store.set()
	decision, rule := e.InboxGate(received(`{"source":"github","title":"x"}`), nil)
	if rule != "stored" || string(decision.TransformPayload) != `{"archive":true,"tier":"fyi"}` || store.reads != reads || ran.count() != 0 {
		t.Fatalf("%s %s: %d reads after %d, %d runs", rule, decision.TransformPayload, store.reads, reads, ran.count())
	}
	e.Refresh()
	if _, rule := e.InboxGate(received(`{"source":"github","title":"x"}`), nil); rule != "" {
		t.Fatalf("after a Refresh: %s", rule)
	}
}

// Rules run in priority order, each setting what it names; one that archives ends the chain, and the deciding rule
// gives its title, else its note, as the reason.
func TestInboxGateRunsInPriorityOrderUntilOneArchives(t *testing.T) {
	t.Parallel()
	rule := func(id string, priority int, more, payload string) Stored {
		raw := fmt.Sprintf(`{"id":%q,"event":"InboxReceived","priority":%d,"match":%s%s,"handler":%s}`, id, priority, fromGitHub, more, filing(payload))
		return Stored{Rule: mustCheck(t, raw), Revision: 1}
	}
	cases := []struct {
		name   string
		rules  []Stored
		want   string
		by     string
		reason string
	}{
		{"an archive ends the chain", []Stored{rule("late", 3, "", `{"tier":"noise","note":"later"}`), rule("first", 1, "", `{"tier":"fyi"}`),
			rule("fold", 2, `,"meta":{"title":"Fold bumps"}`, `{"archive":true,"note":"bumps"}`)},
			`{"archive":true,"tier":"fyi","note":"bumps"}`, "fold", "Fold bumps"},
		{"later tiers win", []Stored{rule("a", 1, "", `{"tier":"fyi","note":"one"}`), rule("b", 2, "", `{"tier":"noise"}`)},
			`{"tier":"noise"}`, "b", ""},
		{"a note after a tier leaves the tier's", []Stored{rule("a", 1, "", `{"tier":"fyi","note":"one"}`), rule("b", 2, "", `{"note":"two"}`)},
			`{"tier":"fyi","note":"one"}`, "a", "one"},
		{"notes alone", []Stored{rule("a", 1, "", `{"note":"one"}`), rule("b", 2, "", `{"note":"two"}`)}, `{"note":"two"}`, "b", "two"},
		{"an archive: false ends nothing", []Stored{rule("a", 1, "", `{"archive":false}`), rule("b", 2, "", `{"archive":true}`)},
			`{"archive":true}`, "b", ""},
		{"nothing matches", []Stored{rule("a", 1, `,"enabled":false`, `{"archive":true}`)}, "", "", ""},
	}
	for _, tc := range cases {
		e := compiled(Dependencies{Store: &memory{revision: 1, rules: tc.rules}, Logf: t.Logf})
		decision, by := e.InboxGate(received(`{"source":"github","title":"x"}`), nil)
		want := hookwire.TransformPayload
		if tc.want == "" {
			want = hookwire.Pass
		}
		if decision.Action != want || string(decision.TransformPayload) != tc.want || by != tc.by || decision.Reason != tc.reason {
			t.Errorf("%s: %s %s %q %q", tc.name, decision.Action, decision.TransformPayload, by, decision.Reason)
		}
	}
}

// Each of the nine Inbox keys takes what it says and leaves the rest; a push never passes for a connector's source.
func TestInboxMatchKeys(t *testing.T) {
	t.Parallel()
	item := `{"source":"lark","adapter_id":"gw","channel_kind":"im_group","conversation":{"id":"chat:10","name":"Alerts"},` +
		`"sender":"Alice","addressed_to":"owner","kind":"group","title":"P2 alert","text":"disk at 91%"}`
	for _, tc := range []struct {
		match string
		want  bool
	}{
		{`{"sources":["lark"]}`, true}, {`{"sources":["github","lark"]}`, true}, {`{"sources":["github"]}`, false},
		{`{"adapter_ids":["gw"]}`, true}, {`{"adapter_ids":["other"]}`, false},
		{`{"channel_kinds":["im_group"]}`, true}, {`{"channel_kinds":["im_dm"]}`, false},
		{`{"conversations":["chat:10"]}`, true}, {`{"conversations":["Alerts"]}`, true}, {`{"conversations":["chat:11"]}`, false},
		{`{"senders":["Alice"]}`, true}, {`{"senders":["alice"]}`, false},
		{`{"addressed_to":["owner"]}`, true}, {`{"addressed_to":["cc"]}`, false},
		{`{"kinds":["group"]}`, true}, {`{"kinds":["mail"]}`, false},
		{`{"title_regex":"^P[0-9] "}`, true}, {`{"title_regex":"^P[0-9]$"}`, false},
		{`{"text_regex":"disk at 9[0-9]%"}`, true}, {`{"text_regex":"cpu"}`, false},
		{`{"sources":["lark"],"senders":["Bob"]}`, false},
		{`{"any":[{"senders":["Bob"]},{"kinds":["group"]}]}`, true},
	} {
		e := compiled(Dependencies{Store: &memory{revision: 1, rules: []Stored{{Rule: mustCheck(t, inboxRule("r", tc.match, filing(`{"archive":true}`)))}}}, Logf: t.Logf})
		if _, rule := e.InboxGate(received(item), nil); (rule != "") != tc.want {
			t.Errorf("%s matched %v", tc.match, rule != "")
		}
	}
	// A push's source is namespaced: it cannot pass for the connector, whatever it calls itself.
	e := compiled(Dependencies{Store: &memory{revision: 1, rules: []Stored{{Rule: mustCheck(t, inboxRule("r", fromGitHub, filing(`{"archive":true}`)))}}}, Logf: t.Logf})
	if _, rule := e.InboxGate(received(`{"source":"http:github","title":"x"}`), nil); rule != "" {
		t.Errorf("a push matched the connector's source: %s", rule)
	}
}

// The shipped Dependabot rule, turned on, takes what Dependabot sent on GitHub: not a person's comment, another bot's or
// a push that calls itself GitHub.
func TestTheDependabotTemplateTakesDependabotAlone(t *testing.T) {
	t.Parallel()
	rule, err := CheckRule(json.RawMessage(templateJSON(t, new(true))))
	if err != nil {
		t.Fatal(err)
	}
	e := compiled(Dependencies{Store: &memory{revision: 1, rules: []Stored{{Rule: rule}}}, Logf: t.Logf})
	for _, tc := range []struct {
		source, sender string
		want           bool
	}{
		{"github", "dependabot[bot]", true}, {"github", "dependabot[bot] (bot)", true},
		{"github", "alice", false}, {"github", "renovate[bot]", false}, {"github", "github-actions[bot] (bot)", false},
		{"http:github", "dependabot[bot]", false},
	} {
		raw, _ := json.Marshal(map[string]string{"source": tc.source, "sender": tc.sender, "title": "Bump demo from 1.0 to 1.1"})
		if _, by := e.InboxGate(received(string(raw)), nil); (by != "") != tc.want {
			t.Errorf("%s from %s: taken %v", tc.source, tc.sender, by != "")
		}
	}
}

// A dry run shows an InboxReceived filing as the gate runs it: a tier leaves the item for the next rule, an archive
// ends the chain.
func TestInboxDryRun(t *testing.T) {
	t.Parallel()
	e := New(Dependencies{Logf: t.Logf})
	kept := func(id string, priority int, payload string) Stored {
		raw := fmt.Sprintf(`{"id":%q,"event":"InboxReceived","priority":%d,"match":%s,"handler":%s}`, id, priority, fromGitHub, filing(payload))
		return Stored{Rule: mustCheck(t, raw)}
	}
	got := e.Preview(received(`{"source":"github","title":"x"}`), []Stored{kept("tier", 1, `{"tier":"fyi"}`),
		kept("file", 2, `{"archive":true}`), kept("after", 3, `{"tier":"noise"}`)})
	var ids []string
	for _, o := range got {
		ids = append(ids, o.RuleID)
	}
	if !slices.Equal(ids, []string{"tier", "file"}) {
		t.Fatalf("%v", got)
	}
}

// An extension's hook that says what its event cannot is dropped before it runs, with a diagnostic.
func TestExtensionRulesAreCheckedToo(t *testing.T) {
	t.Parallel()
	var logged []string
	e := New(Dependencies{Logf: func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
		Rules: func(context.Context, hookwire.Invocation) []hookwire.RuleConfig {
			return []hookwire.RuleConfig{{ID: "demo/inbox", Event: hookwire.InboxReceived, Match: hookwire.Matcher{Sources: []string{"github"}},
				Handler: hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo"}},
				{ID: "demo/tool", Event: hookwire.PreToolCall, Match: hookwire.Matcher{Sources: []string{"github"}},
					Handler: hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo"}}}
		}})
	for _, event := range []hookwire.Event{hookwire.InboxReceived, hookwire.PreToolCall} {
		if got := e.Match(hookwire.Invocation{Event: event, Payload: json.RawMessage(`{"source":"github"}`)}); len(got) != 0 {
			t.Errorf("%s: %v", event, got)
		}
	}
	for _, id := range []string{"demo/inbox", "demo/tool"} {
		if !slices.ContainsFunc(logged, func(line string) bool { return strings.Contains(line, id) }) {
			t.Errorf("no diagnostic of %s: %q", id, logged)
		}
	}
}

// compiled is an engine with its rules compiled, as a host's are before it asks the gate.
func compiled(d Dependencies) *Engine {
	e := New(d)
	e.Refresh()
	return e
}

func received(payload string) hookwire.Invocation {
	return hookwire.Invocation{Event: hookwire.InboxReceived, Payload: json.RawMessage(payload)}
}

func write(t *testing.T, dir, doc string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "rules.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustCheck(t *testing.T, raw string) hookwire.RuleConfig {
	t.Helper()
	rule, err := CheckRule(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return rule
}

// templateJSON is the shipped Dependabot rule with its switch.
func templateJSON(t *testing.T, enabled *bool) []byte {
	t.Helper()
	rule := Templates()[0]
	rule.Enabled = enabled
	if enabled == nil {
		rule.Enabled = new(false)
	}
	raw, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
