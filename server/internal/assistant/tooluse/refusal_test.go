package tooluse

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// refusals records one failed call of a tool for each refusal, all with args, and returns the reasons the stored record
// has of them today, and the record itself.
func refusals(t *testing.T, f *fakeHost, args string, said ...string) (map[string]int, string) {
	t.Helper()
	b := New(f.host())
	b.Load(t.Context())
	for _, refusal := range said {
		b.Record(Call{Tool: "a_tool", Refusal: refusal, Args: json.RawMessage(args)})
	}
	if err := b.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var stored usageDoc
	if err := json.Unmarshal(f.vals[UsageKey], &stored); err != nil {
		t.Fatal(err)
	}
	return stored.Days[f.now.Format(time.DateOnly)][""]["a_tool"].Refusals, string(f.vals[UsageKey])
}

// The record says which refusal it was. A peer's message, a to-do's text and the owner's words, which a refusal quotes,
// brackets, repeats from the call or puts on lines of their own, are not in it.
func TestTheRecordSaysWhichRefusalItWasAndNotWhatSomebodyWrote(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ refusal, args, want string }{
		"a limit":                {"task state is 4321 bytes; the limit is 4096 bytes (trim 225 bytes)", ``, "task state is N bytes; the limit is N bytes …"},
		"a to-do's title":        {`no to-do "Ship the invoice fix": todo_list has their ids`, `{"id":"Ship the invoice fix"}`, "no to-do …: todo_list has their ids"},
		"a title in brackets":    {"you are the agent of task todo_3b511f7cbf5d276f (Ship the invoice fix (mobile)): do it here", ``, "you are the agent of task todo_N …: do it here"},
		"a peer's question":      {`"Later" is no answer; it asks: "Shall we meet at the old mill?"`, ``, "… is no answer; it asks: …"},
		"a message, unmarked":    {"a link may not go out in: Meet me at the old mill on Friday", `{"to":["x",{"text":"Meet me at\nthe old mill on Friday"}]}`, "a link may not go out in: …"},
		"the owner's answer":     {"This question was already answered.\n<persona-context>\n- Tell Bob no.\n</persona-context>", ``, "This question was already answered."},
		"a list of problems":     {"Nothing was written.\n- task 2: no such computer\n- task 3: Bob", ``, "Nothing was written. - task N: no such computer"},
		"a refusal that is JSON": {`{"change":{},"error":"question \"Who is Bob?\" does not find the page"}`, ``, "question … does not find the page"},
		"quoted unmatched paren": {`criterion "x" is none of the to-do's (it has 1. "Confirm a) Bob's invoice fix" 2. "Deploy (v2 (mobile))"); try again`, ``, "criterion … is none of the to-do's …; try again"},
		"depth-3 nested parens":  {`you are on todo_3b511f7cbf5d276f (Deploy API (v2 (Bob's mobile))): wait`, ``, "you are on todo_N …: wait"},
		"multiline arg line 1":   {"rejected: Meet me at the old mill on Friday\nextra detail", `{"text":"Meet me at the old mill on Friday\nBring the contract"}`, "rejected: …"},
		"short before long arg":  {"rejected: Meet me at the old mill on Friday at 3pm", `{"summary":"Meet me at the old mill","text":"Meet me at the old mill on Friday at 3pm"}`, "rejected: …"},
	} {
		kept, record := refusals(t, newFakeHost(), c.args, c.refusal)
		if !maps.Equal(kept, map[string]int{c.want: 1}) {
			t.Errorf("%s: kept %v, want %q", name, kept, c.want)
		}
		for _, wrote := range []string{"invoice", "mobile", "mill", "Friday", "Bob"} {
			if strings.Contains(record, wrote) {
				t.Errorf("%s: the record holds %q", name, wrote)
			}
		}
	}
}

// A secret is masked before anything is cut, so none is left in part at the end of a long refusal either.
func TestASecretInARefusalNeverReachesTheRecord(t *testing.T) {
	t.Parallel()
	for _, refusal := range []string{
		"the hub answered 401 to Authorization: Bearer abcdefghijklmnop",
		"could not fetch https://ada:hunter2@example.com",
		"the token ghp_0123456789abcdef has expired",
		strings.Repeat("a rather long way to say it ", 7) + "sk-abc123def456 is not valid",
	} {
		kept, record := refusals(t, newFakeHost(), ``, refusal)
		if len(kept) != 1 || slices.ContainsFunc([]string{"abcdefgh", "hunter2", "ghp_", "sk-"}, func(s string) bool { return strings.Contains(record, s) }) {
			t.Errorf("%q: kept %v", refusal, kept)
		}
	}
}

// Five reasons of a tool are kept a day, 200 bytes of each at most. One reason with other numbers is the same one, also
// for a manager that goes on with the record another one stored.
func TestTheReasonsOfAToolAreCapped(t *testing.T) {
	t.Parallel()
	f := newFakeHost()
	refusals(t, f, ``, "the note has 4321 bytes", "the note has 820 bytes")
	said := []string{"the note has 12000 bytes"}
	for _, n := range []string{"one", "two", "three", "four", "five", "six"} {
		said = append(said, fmt.Sprintf("reason %s%s", n, strings.Repeat(" and more", 40)))
	}
	kept, record := refusals(t, f, ``, said...)
	if len(kept) != 5 || kept["the note has N bytes"] != 3 || !strings.Contains(record, `"errors":9`) {
		t.Fatalf("kept %v of %s", kept, record)
	}
	for why := range kept {
		if len(why) > 200 {
			t.Errorf("%d bytes: %s", len(why), why)
		}
	}
	f.advance(24 * time.Hour)
	if kept, _ := refusals(t, f, ``, "reason six"); !maps.Equal(kept, map[string]int{"reason six": 1}) {
		t.Fatalf("the next day kept %v", kept)
	}
	if kept, _ := refusals(t, newFakeHost(), ``, "   \n\t  "); len(kept) != 0 {
		t.Fatalf("whitespace-only refusal kept %v", kept)
	}
}
