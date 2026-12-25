package connector

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const larkSend = "POST /conversations/oc_1/messages"

func ghRule(repo string, number any) Rule {
	return Rule{Connector: "github", Action: "github_comment", Match: map[string]any{"repo": repo, "number": number}, Decision: Allow}
}

// ghUserRule and larkUserRule are the one-chat rules a user keeps for the comments on example-org/example-repo#12 and
// for the messages of Lark conversation oc_1.
func ghUserRule() UserRule { return UserRule{Rule: ghRule("example-org/example-repo", float64(12))} }

func larkUserRule() UserRule {
	return UserRule{Rule: Rule{Connector: Lark, Action: larkSend, Decision: Allow}}
}

// A rule is a user's only when it is exactly one chat's allow: every other decision, a pattern for the chat, a loose
// or extra match, another action or route is refused, so a stored or edited rule cannot widen what the user chose.
func TestUserRuleValidate(t *testing.T) {
	lark := func(action string, m map[string]any) Rule {
		return Rule{Connector: "lark", Action: action, Match: m, Decision: Allow}
	}
	for _, c := range []struct {
		name string
		rule Rule
		ok   bool
	}{
		{"Lark messages of one conversation", lark(larkSend, nil), true},
		{"with an empty match map", lark(larkSend, map[string]any{}), true},
		{"GitHub, number as JSON gives it", ghRule("example-org/example-repo", float64(12)), true},
		{"GitHub, number as Go has it", ghRule("example-org/example-repo", 12), true},

		{"confirm", Rule{Connector: "lark", Action: larkSend, Decision: Confirm}, false},
		{"deny", Rule{Connector: "lark", Action: larkSend, Decision: Deny}, false},
		{"no decision", Rule{Connector: "lark", Action: larkSend}, false},
		{"everything", Rule{Connector: "*", Action: "*", Decision: Allow}, false},
		{"every Lark call", lark("*", nil), false},
		{"every conversation", lark("POST /conversations/*/messages", nil), false},
		{"all that follows", lark("POST /conversations/**", nil), false},
		{"a conversation's whole path", lark("POST /conversations/oc_1/**", nil), false},
		{"Lark with a match", lark(larkSend, map[string]any{"text": "hi"}), false},
		{"images", lark("POST /conversations/oc_1/images", nil), false},
		{"a reply", lark("POST /messages/om_1/replies", nil), false},
		{"a reply in a conversation", lark("POST /conversations/oc_1/messages/om_1/replies", nil), false},
		{"another method", lark("PUT /conversations/oc_1/messages", nil), false},
		{"a lowercase method", lark("post /conversations/oc_1/messages", nil), false},
		{"a space after the path", lark(larkSend+" ", nil), false},
		{"a pattern connector", Rule{Connector: "lar*", Action: larkSend, Decision: Allow}, false},
		{"GitHub without a match", Rule{Connector: "github", Action: "github_comment", Decision: Allow}, false},
		{"GitHub with a repository only", Rule{Connector: "github", Action: "github_comment", Match: map[string]any{"repo": "example-org/example-repo"}, Decision: Allow}, false},
		{"GitHub with a number only", Rule{Connector: "github", Action: "github_comment", Match: map[string]any{"number": float64(12)}, Decision: Allow}, false},
		{"GitHub with a repository pattern", ghRule("example-org/*", float64(12)), false},
		{"GitHub with a number as text", ghRule("example-org/example-repo", "12"), false},
		{"GitHub with a half number", ghRule("example-org/example-repo", 1.5), false},
		{"GitHub with number 0", ghRule("example-org/example-repo", float64(0)), false},
		{"GitHub with a number past the limit", ghRule("example-org/example-repo", float64(1e9)), false},
		{"GitHub with a bad repository", ghRule("../x", float64(1)), false},
		{"GitHub with a body match", Rule{Connector: "github", Action: "github_comment",
			Match: map[string]any{"repo": "example-org/example-repo", "number": float64(12), "body": "*"}, Decision: Allow}, false},
		{"GitHub reviews", Rule{Connector: "github", Action: "github_review",
			Match: map[string]any{"repo": "example-org/example-repo", "number": float64(12)}, Decision: Allow}, false},
		{"every GitHub write", Rule{Connector: "github", Action: "github_*",
			Match: map[string]any{"repo": "example-org/example-repo", "number": float64(12)}, Decision: Allow}, false},
		{"another connector", Rule{Connector: "chatapp", Action: "chatapp_send", Match: map[string]any{"chat": "u1"}, Decision: Allow}, false},
		{"mail", Rule{Connector: "mail", Action: "mail_send", Match: map[string]any{"to": "a@example.com"}, Decision: Allow}, false},
	} {
		err := (UserRule{Rule: c.rule}).Validate()
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

// ghFake is a connector with GitHub's id and its two write actions, with the arguments the gate sees.
func ghFake() (*fake, Connector) {
	f := &fake{id: "github", status: Status{State: StateOK}}
	return f, writer{f}
}

// quiet is a GitHub-like writer whose writes keep no record, so calls from several goroutines share nothing.
type quiet struct{ writer }

func (quiet) Do(context.Context, string, json.RawMessage) (string, error) { return "done", nil }

// outcome is what happened to a write: it ran unasked, it ran after the user said yes, or it was refused (a deny, or
// the user's no).
func outcome(ctx context.Context, r *Registry, tool, args string, answer bool) string {
	asked := 0
	ask := func(context.Context, string, json.RawMessage) bool { asked++; return answer }
	res := r.Call(ctx, tool, json.RawMessage(args), ask)
	switch {
	case res.IsError:
		return "refused"
	case asked > 0:
		return "ran after a card"
	}
	return "ran"
}

const (
	cmt12 = `{"repo":"example-org/example-repo","number":12,"body":"ok"}`
	cmt13 = `{"repo":"example-org/example-repo","number":13,"body":"ok"}`
)

// A chat the user stopped asking about goes through without a card, and every other write still asks: another issue,
// another repository, another action, arguments that do not name the chat the way the rule does. Adding the rule and
// dropping it again take effect on the next write, with no restart.
func TestUserRuleLetsOneChatThrough(t *testing.T) {
	ctx := context.Background()
	_, conn := ghFake()
	r := NewRegistry(nil)
	if err := r.Add(conn); err != nil {
		t.Fatal(err)
	}
	var sent []Sent
	r.SetSent(func(_ context.Context, s Sent) { sent = append(sent, s) })
	rule := ghUserRule()
	// Kept and read back as JSON, which is what a store will do: the rule must still match (numbers become float64).
	raw, _ := json.Marshal([]UserRule{rule})
	var kept []UserRule
	if err := json.Unmarshal(raw, &kept); err != nil {
		t.Fatal(err)
	}

	if got := outcome(ctx, r, "github_comment", cmt12, true); got != "ran after a card" {
		t.Fatalf("before the rule: %s", got)
	}
	if err := r.SetUserRules(kept); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, tool, args, want string }{
		{"the chat", "github_comment", cmt12, "ran"},
		{"the chat, other words", "github_comment", `{"repo":"example-org/example-repo","number":12,"body":"something else"}`, "ran"},
		{"another number", "github_comment", cmt13, "ran after a card"},
		{"another repository", "github_comment", `{"repo":"example-org/other","number":12,"body":"ok"}`, "ran after a card"},
		{"another owner", "github_comment", `{"repo":"other-org/example-repo","number":12,"body":"ok"}`, "ran after a card"},
		{"another action on the chat", "github_note", cmt12, "ran after a card"},
		{"the thread page's form", "github_comment", `{"chat":"example-org/example-repo#12","text":"ok"}`, "ran after a card"},
		{"a number as text", "github_comment", `{"repo":"example-org/example-repo","number":"12","body":"ok"}`, "ran after a card"},
		{"no number", "github_comment", `{"repo":"example-org/example-repo","body":"ok"}`, "ran after a card"},
		{"nothing", "github_comment", `{}`, "ran after a card"},
	} {
		if got := outcome(ctx, r, c.tool, c.args, true); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	// What the rule let through is in the ledger as a rule, with the rule that did.
	if s := sent[1]; s.Through.Kind != ThroughRule || s.Through.Rule == nil || s.Through.Rule.Match["repo"] != "example-org/example-repo" {
		t.Errorf("let through by %+v", s.Through)
	}
	// A card the user declines still stops everything else.
	if got := outcome(ctx, r, "github_comment", cmt13, false); got != "refused" {
		t.Errorf("a declined card: %s", got)
	}

	// Dropped, it asks again; set again, it does not.
	if err := r.SetUserRules(nil); err != nil {
		t.Fatal(err)
	}
	if got := outcome(ctx, r, "github_comment", cmt12, true); got != "ran after a card" {
		t.Errorf("after dropping the rule: %s", got)
	}
	_ = r.SetUserRules(kept)
	if got := outcome(ctx, r, "github_comment", cmt12, true); got != "ran" {
		t.Errorf("after setting it again: %s", got)
	}
}

// The hand-written rules come first: one that matches the chat and denies or confirms still wins over the user's
// allow, and a hand-written rule for somewhere else changes nothing.
func TestUserRuleComesAfterHandWritten(t *testing.T) {
	rule := ghUserRule()
	for _, c := range []struct {
		name string
		hand []Rule
		want string
	}{
		{"none", nil, "ran"},
		{"a deny of the repository", []Rule{{Connector: "github", Action: "github_comment", Match: map[string]any{"repo": "example-org/*"}, Decision: Deny}}, "refused"},
		{"a deny of every GitHub write", []Rule{{Connector: "github", Action: "*", Decision: Deny}}, "refused"},
		{"a deny of everything", []Rule{{Connector: "*", Action: "*", Decision: Deny}}, "refused"},
		{"a confirm of the chat", []Rule{{Connector: "github", Action: "github_comment", Match: map[string]any{"number": float64(12)}, Decision: Confirm}}, "ran after a card"},
		{"a confirm of everything", []Rule{{Connector: "*", Action: "*", Decision: Confirm}}, "ran after a card"},
		{"a deny of another repository", []Rule{{Connector: "github", Action: "github_comment", Match: map[string]any{"repo": "other-org/*"}, Decision: Deny}}, "ran"},
		{"a hand-written allow of the same chat", []Rule{{Connector: "github", Action: "github_comment", Match: map[string]any{"repo": "example-org/*"}, Decision: Allow}}, "ran"},
	} {
		_, conn := ghFake()
		r := NewRegistry(c.hand)
		_ = r.Add(conn)
		if err := r.SetUserRules([]UserRule{rule}); err != nil {
			t.Fatal(err)
		}
		if got := outcome(context.Background(), r, "github_comment", cmt12, true); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	// The order is the contract, not just the outcome: hand-written rules, then the user's.
	r := NewRegistry([]Rule{{Connector: "x", Action: "x_a", Decision: Deny}})
	_ = r.SetUserRules([]UserRule{rule})
	if got := r.gateRules(); len(got) != 2 || got[0].Connector != "x" || got[1].Connector != "github" {
		t.Errorf("order %+v", got)
	}
}

// An allow of the user's is clamped like any allow: a connector's confirm_always action and a health conversation's
// write still ask, with the user's rule there.
func TestUserRuleIsClampedLikeAnyAllow(t *testing.T) {
	rule := ghUserRule()
	f := &fake{id: "github", status: Status{State: StateOK}}
	r := NewRegistry(nil)
	_ = r.Add(guarded{f}) // github_comment is in its confirm_always
	_ = r.SetUserRules([]UserRule{rule})
	if got := outcome(context.Background(), r, "github_comment", cmt12, true); got != "ran after a card" {
		t.Errorf("confirm_always: %s", got)
	}
	if got := outcome(context.Background(), r, "github_comment", cmt12, false); got != "refused" || len(f.did) != 1 {
		t.Errorf("confirm_always, declined: %s, did %v", got, f.did)
	}

	_, conn := ghFake()
	r = NewRegistry(nil)
	_ = r.Add(conn)
	_ = r.SetUserRules([]UserRule{rule})
	if got := outcome(ConfirmEach(context.Background()), r, "github_comment", cmt12, true); got != "ran after a card" {
		t.Errorf("a health conversation: %s", got)
	}
	if got := outcome(context.Background(), r, "github_comment", cmt12, true); got != "ran" {
		t.Errorf("elsewhere: %s", got)
	}
}

// With no user rule the gate decides exactly as before: the same outcome for the hand-written rules of the other
// tests, whether SetUserRules was never called, was given nothing, or had rules that were dropped again.
func TestNoUserRulesDecideAsBefore(t *testing.T) {
	rule := ghUserRule()
	sets := map[string][]Rule{
		"no rules":    nil,
		"allow all":   {{Connector: "*", Action: "*", Decision: Allow}},
		"deny all":    {{Connector: "*", Action: "*", Decision: Deny}},
		"confirm all": {{Connector: "*", Action: "*", Decision: Confirm}},
		"a note denied, one repository allowed": {
			{Connector: "github", Action: "github_note", Decision: Deny},
			{Connector: "github", Action: "github_comment", Match: map[string]any{"repo": "example-org/*"}, Decision: Allow}},
		"the chat's own shape by hand": {ghRule("example-org/example-repo", float64(12))},
	}
	calls := []struct{ tool, args string }{
		{"github_comment", cmt12}, {"github_comment", cmt13}, {"github_comment", `{"repo":"other/x","number":1}`},
		{"github_note", cmt12}, {"github_comment", `{}`}, {"github_read", `{}`},
	}
	for name, hand := range sets {
		variants := map[string]*Registry{}
		for _, v := range []string{"untouched", "nil", "empty", "set then dropped"} {
			_, conn := ghFake()
			r := NewRegistry(hand)
			_ = r.Add(conn)
			switch v {
			case "nil":
				_ = r.SetUserRules(nil)
			case "empty":
				_ = r.SetUserRules([]UserRule{})
			case "set then dropped":
				_ = r.SetUserRules([]UserRule{rule})
				_ = r.SetUserRules(nil)
			}
			variants[v] = r
		}
		for _, call := range calls {
			for _, answer := range []bool{true, false} {
				want := outcome(context.Background(), variants["untouched"], call.tool, call.args, answer)
				for v, r := range variants {
					if got := outcome(context.Background(), r, call.tool, call.args, answer); got != want {
						t.Errorf("%s, %s %s (card answered %v), %s: %s, untouched says %s", name, call.tool, call.args, answer, v, got, want)
					}
				}
			}
		}
		for v, r := range variants {
			if got := r.gateRules(); !reflect.DeepEqual(got, hand) {
				t.Errorf("%s, %s: the gate's rules are %+v, not %+v", name, v, got, hand)
			}
			if r.UserRules() != nil {
				t.Errorf("%s, %s: user rules %+v", name, v, r.UserRules())
			}
		}
	}
}

// SetUserRules takes only what Validate lets through, leaves the rest out and says which, and still sets the good ones.
// One rule to a chat, and a rule changed afterwards by its owner changes nothing in the gate.
func TestSetUserRulesKeepsOnlyOneChatAllows(t *testing.T) {
	good := ghUserRule()
	lark := larkUserRule()
	r := NewRegistry(nil)
	err := r.SetUserRules([]UserRule{
		{Rule: Rule{Connector: "*", Action: "*", Decision: Allow}},
		good,
		{Rule: Rule{Connector: "github", Action: "github_comment", Match: map[string]any{"repo": "example-org/example-repo", "number": float64(12)}, Decision: Confirm}},
		{Rule: Rule{Connector: "lark", Action: "POST /conversations/*/messages", Decision: Allow}},
		good,
		lark,
	})
	if err == nil || !strings.Contains(err.Error(), "user rule 0") || !strings.Contains(err.Error(), "user rule 2") || !strings.Contains(err.Error(), "user rule 3") ||
		strings.Contains(err.Error(), "user rule 1") || strings.Contains(err.Error(), "user rule 4") {
		t.Fatalf("error %v", err)
	}
	got := r.UserRules()
	if len(got) != 2 || got[0].Connector != "github" || got[1].Connector != "lark" {
		t.Fatalf("set %+v", got)
	}
	good.Rule.Match["repo"] = "example-org/*" // the owner changing its copy later
	if got := r.UserRules(); got[0].Match["repo"] != "example-org/example-repo" {
		t.Fatalf("the gate's rule followed the owner's copy: %+v", got[0])
	}
	if err := r.SetUserRules([]UserRule{lark}); err != nil || len(r.UserRules()) != 1 {
		t.Fatalf("replace: %v %+v", err, r.UserRules())
	}
	var none *Registry
	if none.UserRules() != nil {
		t.Fatal("a nil registry has user rules")
	}
}

// The rules can change while writes are gated (the manager sets them when the user makes or drops one): no call sees a
// half-set list, and under -race nothing races.
func TestUserRulesChangeWhileCalling(t *testing.T) {
	rule := ghUserRule()
	r := NewRegistry([]Rule{{Connector: "github", Action: "github_note", Decision: Deny}})
	_ = r.Add(quiet{writer{&fake{id: "github", status: Status{State: StateOK}}}})
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := range 200 {
				if (i+j)%2 == 0 {
					_ = r.SetUserRules([]UserRule{rule})
				} else {
					_ = r.SetUserRules(nil)
				}
				_ = r.UserRules()
			}
		}()
		go func() {
			defer wg.Done()
			for range 200 {
				if got := outcome(context.Background(), r, "github_comment", cmt12, true); got != "ran" && got != "ran after a card" {
					t.Errorf("comment: %s", got)
				}
				if got := outcome(context.Background(), r, "github_note", cmt12, true); got != "refused" {
					t.Errorf("a denied action: %s", got)
				}
			}
		}()
	}
	wg.Wait()
}

// LarkRules is what the node's gate is served: the user's Lark rules as the node reads them ("<METHOD> <path>"), and
// nothing of a GitHub rule, whose action is a tool's name.
func TestUserRulesAsTheNodesGateReadsThem(t *testing.T) {
	lark := larkUserRule()
	gh := ghUserRule()
	r := NewRegistry(nil)
	_ = r.SetUserRules([]UserRule{gh, lark})
	got := LarkRules(r.UserRules(), nil)
	if want := []proto.LarkRule{{Method: "POST", Path: "/conversations/oc_1/messages", Action: "allow"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, want %+v", got, want)
	}
	if got := LarkRules(NewRegistry(nil).UserRules(), nil); got != nil {
		t.Fatalf("no rules: %+v", got)
	}
}

// A rule built in Go with an int (or int64) for the number passes Validate, but the gate compares a Match with the
// arguments as JSON gave them, where a number is a float64: left as it is the rule would never match. It is set the
// way the gate reads it, and is the same rule as one with a float64.
func TestSetUserRulesGivesTheGateAFloatNumber(t *testing.T) {
	for _, number := range []any{12, int64(12), float64(12)} {
		_, conn := ghFake()
		r := NewRegistry(nil)
		_ = r.Add(conn)
		if err := r.SetUserRules([]UserRule{{Rule: ghRule("example-org/example-repo", number)}}); err != nil {
			t.Fatalf("%T: %v", number, err)
		}
		if got, ok := r.UserRules()[0].Match["number"].(float64); !ok || got != 12 {
			t.Errorf("%T: the gate's rule has %#v", number, r.UserRules()[0].Match["number"])
		}
		if got := outcome(context.Background(), r, "github_comment", cmt12, true); got != "ran" {
			t.Errorf("%T: the chat of the rule: %s", number, got)
		}
		if got := outcome(context.Background(), r, "github_comment", cmt13, true); got != "ran after a card" {
			t.Errorf("%T: another issue: %s", number, got)
		}
	}
	// The same chat in two forms is one rule.
	r := NewRegistry(nil)
	if err := r.SetUserRules([]UserRule{{Rule: ghRule("example-org/example-repo", 12)}, {Rule: ghRule("example-org/example-repo", float64(12))}}); err != nil || len(r.UserRules()) != 1 {
		t.Errorf("two forms of one chat: %v, %+v", err, r.UserRules())
	}
	// The owner's copy is not changed.
	own := UserRule{Rule: ghRule("example-org/example-repo", 12)}
	_ = r.SetUserRules([]UserRule{own})
	if _, still := own.Rule.Match["number"].(int); !still {
		t.Errorf("the caller's rule was changed: %#v", own.Rule.Match["number"])
	}
}

// A write a user's rule let through is told apart in what Sent says (the ledger's let_through keeps kind "rule" for it, as
// for a hand-written rule, and adds a mark): so is not one a hand-written allow or a card let through, even when the
// hand-written rule is for the very same chat.
func TestSentSaysWhenAUserRuleLetItThrough(t *testing.T) {
	user := ghUserRule()
	handForRepo := Rule{Connector: "github", Action: "github_comment", Match: map[string]any{"repo": "example-org/hand"}, Decision: Allow}
	_, conn := ghFake()
	r := NewRegistry([]Rule{handForRepo})
	_ = r.Add(conn)
	var got []Sent
	r.SetSent(func(_ context.Context, s Sent) { got = append(got, s) })
	_ = r.SetUserRules([]UserRule{user})
	ask := func(context.Context, string, json.RawMessage) bool { return true }
	call := func(args string) Sent {
		t.Helper()
		got = nil
		if res := r.Call(context.Background(), "github_comment", json.RawMessage(args), ask); res.IsError || len(got) != 1 {
			t.Fatalf("%s: %+v, told %d", args, res, len(got))
		}
		return got[0]
	}
	if s := call(cmt12); s.Through.Kind != ThroughRule || !s.Through.UserRule || s.Through.Rule == nil || s.Through.Rule.Match["repo"] != "example-org/example-repo" {
		t.Errorf("the user's rule: %+v", s.Through)
	}
	if s := call(`{"repo":"example-org/hand","number":3,"body":"x"}`); s.Through.Kind != ThroughRule || s.Through.UserRule {
		t.Errorf("a hand-written rule: %+v", s.Through)
	}
	if s := call(cmt13); s.Through.Kind != ThroughCard || s.Through.UserRule {
		t.Errorf("a card: %+v", s.Through)
	}
	// The mark is not in the rule's JSON, which a hand-written file could say too.
	raw, _ := json.Marshal(call(cmt12).Through.Rule)
	if strings.Contains(string(raw), "user") || strings.Contains(string(raw), "from") {
		t.Errorf("the rule as JSON: %s", raw)
	}
	var fromFile Rule
	if err := json.Unmarshal([]byte(`{"connector":"github","action":"github_comment","decision":"allow","fromUser":true,"user_rule":true}`), &fromFile); err != nil || fromFile.fromUser {
		t.Errorf("a rule of a file cannot say it is the user's: %+v, %v", fromFile, err)
	}
}
