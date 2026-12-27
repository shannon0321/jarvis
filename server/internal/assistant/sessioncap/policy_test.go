package sessioncap

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestMachineSourcePinsOnlyInDerivedAllows(t *testing.T) {
	for _, bad := range []string{
		`"worker":{"allow":["source:android@one"]}`,
		`"phone":{"extends":"worker","deny":["source:android@one"]}`,
		`"phone":{"extends":"worker","allow":["source:android@one","source:android@two"]}`,
		`"phone":{"extends":"worker","allow":["source:android@"]}`,
	} {
		if _, err := ParseToolPolicy([]byte(`{"version":1,"roles":{` + bad + `}}`)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, deny := range []bool{false, true} {
		base := `{}`
		if deny {
			base = `{"deny":["source:android"]}`
		}
		doc := `{"version":1,"roles":{"worker":` + base + `,"phone":{"extends":"worker","allow":["source:android@one","source:android@one"]}}}`
		p, err := ParseToolPolicy([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		role := p.Derived("phone")
		if got := role.RemoteSources()["android"]; got != "one" || len(role.Allow) != 1 {
			t.Fatalf("normalized machine grant = %q, allow = %v", got, role.Allow)
		}
		under := Builtin(Worker, nil).Under(role)
		if _, _, allows := under.Select("android_list", []string{"mcp", "source:android", "tag:read"}, false); allows == deny {
			t.Fatalf("machine grant allowed=%t with inherited source denial=%t", allows, deny)
		}
	}
	p, err := ParseToolPolicy([]byte(`{"version":1,"roles":{"worker":{"deny":["android_mobile_launch_app"]},"phone":{"extends":"worker","allow":["source:android@one"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	role := Builtin(Worker, nil).Under(p.Derived("phone"))
	tags := []string{"mcp", "source:android", "tag:write"}
	if allows(role, "android_mobile_launch_app", tags, false) || !allows(role, "android_mobile_swipe", tags, false) {
		t.Fatal("the pin must preserve the inherited exact denial and allow the other tool")
	}
}

// The demo tool of a brokered source: its name, its source and its tags, as toolreg passes them.
const demoTool = "demo_write_item"

var demoTags = []string{"mcp", "source:demo", "tag:mcp", "tag:write"}

// bySpecificity are selectors of each closeness to the demo tool: none, a tag (1), its source (2), its name (3).
var bySpecificity = [4][]string{nil, {"tag:write"}, {"source:demo"}, {demoTool}}

// Every pair of a yes and a no selector at every closeness: the closest wins, and at one closeness no does (deny, lazy,
// ask). want[y][n] is +1 yes, -1 no, 0 unsaid.
func TestPolicyPrecedenceMatrix(t *testing.T) {
	want := [4][4]int{
		{0, -1, -1, -1},
		{1, -1, -1, -1},
		{1, 1, -1, -1},
		{1, 1, 1, -1},
	}
	for y := range 4 {
		for n := range 4 {
			yes, no := bySpecificity[y], bySpecificity[n]
			k := &KindPolicy{Allow: yes, Deny: no, Eager: yes, Lazy: no, AllowExec: yes, Ask: no}
			if got := k.eligible(demoTool, demoTags); got != want[y][n] {
				t.Errorf("allow %v deny %v: %d, want %d", yes, no, got, want[y][n])
			}
			if got := k.disclosed(demoTool, demoTags); got != want[y][n] {
				t.Errorf("eager %v lazy %v: %d, want %d", yes, no, got, want[y][n])
			}
			approval := map[int]string{1: ApprovalAllowExec, -1: ApprovalAsk, 0: ""}[want[y][n]]
			if got := k.Approval(demoTool, demoTags); got != approval {
				t.Errorf("allow_exec %v ask %v: %q, want %q", yes, no, got, approval)
			}
		}
	}
	// A tag selector matches a capability tag as well as a label; a source selector only its source.
	for selector, matches := range map[string]bool{"tag:mcp": true, "tag:write": true, "tag:read": false, "source:demo": true,
		"source:ci": false, "tag:demo": false, "demo_write": false} {
		if got := closeness([]string{selector}, demoTool, demoTags) > 0; got != matches {
			t.Errorf("%s matches %v, want %v", selector, got, matches)
		}
	}
}

func allows(p Policy, name string, tags []string, workNode bool) bool {
	_, _, ok := p.Select(name, tags, workNode)
	return ok
}

// The owner's policy widens and narrows the built-in role, the floor stays, and the ceilings hold over what it allows.
func TestPolicyOverTheRole(t *testing.T) {
	assistantTags := []string{"assistant", "todo", "todo:write", "tag:todo", "tag:write"}
	worker := Builtin(Worker, nil).Under(&KindPolicy{Allow: []string{"todo_create", "tag:extension"}, Deny: []string{"tag:write", "a2a_create"}})
	report := []string{"worker", "supervision:report", "tag:supervision", "tag:write"}
	if !allows(worker, "report_to_supervisor", report, false) || worker.Disabled("report_to_supervisor", report, false) {
		t.Error("a deny moved the worker's floor")
	}
	if allows(worker, "a2a_create", []string{"a2a", "tag:a2a", "tag:write"}, false) || !worker.Disabled("a2a_create", []string{"a2a", "tag:a2a"}, false) {
		t.Error("deny did not remove a base tool")
	}
	// An exact allow beats the tag deny that would take it.
	if !allows(worker, "todo_create", assistantTags, false) {
		t.Error("allow did not widen the worker")
	}
	if allows(Builtin(Worker, nil), "todo_create", assistantTags, false) {
		t.Error("the worker has todo_create without the policy")
	}
	// A tool the role never had is not "disabled" by the policy.
	if worker.Disabled("todo_update", assistantTags, false) {
		t.Error("a tool outside the role reads as disabled by the owner")
	}

	// A supervisor acts within its scope: the assistant's tools are not granted to it, others are.
	supervisor := Builtin(Supervisor, nil).Under(&KindPolicy{Allow: []string{"todo_create", "demo_get_item"},
		Deny: []string{"task_review", "interaction_answer"}})
	if allows(supervisor, "todo_create", assistantTags, false) {
		t.Error("a supervisor was granted an assistant tool its scope refuses")
	}
	if !allows(supervisor, "demo_get_item", []string{"extension:shared", "tag:extension"}, false) {
		t.Error("a supervisor was not granted an extension tool")
	}
	for _, floorTool := range []string{"task_review", "interaction_answer"} {
		if !allows(supervisor, floorTool, []string{"assistant"}, false) {
			t.Errorf("%s left the supervisor's floor", floorTool)
		}
	}
	// A supervisor is not on a work computer, whatever it is allowed there.
	if allows(supervisor, "demo_get_item", []string{"extension:shared"}, true) {
		t.Error("an allow reached a supervisor on a work computer")
	}

	// Main's floor.
	main := Builtin(Main, nil).Under(&KindPolicy{Deny: []string{"persona_settings", "tag:assistant"}, Ask: []string{"persona_settings"}})
	if !allows(main, "persona_settings", []string{"assistant", "settings"}, false) || main.Asks("persona_settings", []string{"assistant"}) {
		t.Error("the policy moved Main's floor")
	}
	if allows(main, "todo_get", []string{"assistant", "todo"}, false) {
		t.Error("deny tag:assistant left an assistant tool")
	}

	// A guest keeps only its grant.
	guest := Builtin(Guest, []string{"demo_get_item"}).Under(&KindPolicy{Allow: []string{"demo_list_items", "todo_get"}, Deny: []string{"demo_get_item"}})
	if allows(guest, "demo_list_items", []string{"extension:guest"}, false) || allows(guest, "todo_get", []string{"assistant"}, false) {
		t.Error("a guest was given what it was not granted")
	}
	if allows(guest, "demo_get_item", []string{"extension:guest"}, false) {
		t.Error("deny did not remove a guest's grant")
	}
	// A guest hint that was not verified gets nothing, whatever a policy says.
	if allows(Builtin("", nil).Under(&KindPolicy{Allow: []string{"tag:assistant"}}), "todo_get", []string{"assistant"}, false) {
		t.Error("an unverified caller was given a tool")
	}

	// A custom role layer still narrows what the owner allows.
	layered := Builtin(Worker, nil).Under(&KindPolicy{Allow: []string{"todo_create"}})
	layered.layers = []RoleCapabilityProfile{{ID: "reviewer", Extends: Worker, AllowTools: []string{"a2a_read"}}}
	if allows(layered, "todo_create", assistantTags, false) {
		t.Error("an allow went past a custom layer")
	}

	// Asking.
	asking := Builtin(Main, nil).Under(&KindPolicy{Ask: []string{"tag:write"}, AllowExec: []string{"todo_create"}})
	if asking.Asks("todo_create", assistantTags) || !asking.Asks("todo_update", assistantTags) || asking.Asks("todo_get", []string{"tag:read"}) {
		t.Error("ask and allow_exec did not decide by closeness")
	}

	// Without a policy, nothing changes.
	plain := Builtin(Worker, nil)
	if plain.Asks("a2a_send", nil) || plain.Disabled("a2a_send", []string{"a2a"}, false) || plain.Widens() || plain.Owner() != nil {
		t.Error("a role without a policy has one")
	}
}

func TestParseToolPolicyIsStrict(t *testing.T) {
	for name, doc := range map[string]string{
		"an unknown field":  `{"version":1,"roles":{},"extra":1}`,
		"an unknown list":   `{"version":1,"roles":{"main":{"allows":[]}}}`,
		"an unknown role":   `{"version":1,"roles":{"reviewer":{}}}`,
		"a version":         `{"version":2,"roles":{}}`,
		"no version":        `{"roles":{}}`,
		"trailing data":     `{"version":1} {}`,
		"not an object":     `[]`,
		"a bad source":      `{"version":1,"roles":{"main":{"allow":["source:Demo_x"]}}}`,
		"a source as a tag": `{"version":1,"roles":{"main":{"allow":["tag:source:demo"]}}}`,
		"a bad name":        `{"version":1,"roles":{"main":{"allow":["mcp:demo:tool"]}}}`,
		"a space":           `{"version":1,"roles":{"main":{"deny":["a b"]}}}`,
		"a number":          `{"version":1,"roles":{"main":{"deny":[1]}}}`,
	} {
		if _, err := ParseToolPolicy([]byte(doc)); err == nil {
			t.Errorf("%s was accepted: %s", name, doc)
		}
	}
	p, err := ParseToolPolicy([]byte(`{"roles":{"worker":{"deny":["a2a_create","a2a_create"],"allow":[]},"main":{},"guest":null},"version":1}`))
	if err != nil {
		t.Fatal(err)
	}
	const canonical = `{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}`
	if got := string(p.Canonical()); got != canonical {
		t.Fatalf("canonical %s", got)
	}
	again, err := ParseToolPolicy(p.Canonical())
	if err != nil || string(again.Canonical()) != canonical {
		t.Fatalf("not stable: %s %v", again.Canonical(), err)
	}
	if empty, err := ParseToolPolicy([]byte(`{"version":1}`)); err != nil || string(empty.Canonical()) != `{"version":1,"roles":{}}` {
		t.Fatalf("empty: %s %v", empty.Canonical(), err)
	}
	if err := p.CheckTags(func(string) bool { return false }); err != nil {
		t.Fatalf("no tag selector: %v", err)
	}
	tagged, err := ParseToolPolicy([]byte(`{"version":1,"roles":{"main":{"deny":["tag:wrtie"]}}}`))
	if err != nil || tagged.CheckTags(func(tag string) bool { return tag == "write" }) == nil {
		t.Fatalf("a mistyped tag was accepted: %v", err)
	}
}

func policyOf(t *testing.T, doc string) ToolPolicy {
	t.Helper()
	p, err := ParseToolPolicy([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// What could reach a tool that no list holds yet: a new allow or allow_exec, or a removed deny or ask, of a source, a
// tag or an unknown name. A listed tool's own gain is read off the lists.
func TestLater(t *testing.T) {
	known := func(name string) bool { return name == "a2a_create" }
	selectors := func(before, after string) []string {
		var out []string
		for _, s := range Later(policyOf(t, before), policyOf(t, after), known) {
			out = append(out, string(s.Kind)+" "+s.List+" "+s.Selector)
		}
		return out
	}
	const none = `{"version":1}`
	denying := `{"version":1,"roles":{"worker":{"deny":["source:demo","a2a_create","demo_tool"],"ask":["tag:write"]}}}`
	for _, tc := range []struct {
		before, after string
		want          []string
	}{
		{none, `{"version":1,"roles":{"worker":{"allow":["source:demo","a2a_create","tag:read","demo_tool"],"allow_exec":["source:ci"]}}}`,
			[]string{"worker allow source:demo", "worker allow tag:read", "worker allow demo_tool", "worker allow_exec source:ci"}},
		{denying, none, []string{"worker deny source:demo", "worker deny demo_tool", "worker ask tag:write"}},
		{none, denying, nil},
		{none, `{"version":1,"roles":{"worker":{"eager":["source:demo"],"lazy":["tag:write"]}}}`, nil},
		// A scheduled run takes its own entry: moving one is a change there.
		{`{"version":1,"roles":{"assistant":{"deny":["source:demo"]}}}`, `{"version":1,"roles":{"scheduled":{"deny":["source:demo"]}}}`,
			[]string{"assistant deny source:demo"}},
	} {
		if got := selectors(tc.before, tc.after); !slices.Equal(got, tc.want) {
			t.Errorf("%s → %s: %v, want %v", tc.before, tc.after, got, tc.want)
		}
	}
	floor, unknown := policyOf(t, `{"version":1,"roles":{"worker":{"deny":["report_to_supervisor","a2a_creat"],"allow":["report_to_supervisor"]}}}`).
		Notes(func(name string) bool { return name == "report_to_supervisor" })
	if len(floor) != 1 || floor[0].Selector != "report_to_supervisor" || floor[0].List != "deny" || len(unknown) != 1 || unknown[0].Selector != "a2a_creat" {
		t.Errorf("notes: floor %v, unknown %v", floor, unknown)
	}
}

// A stored policy that no longer decodes keeps the last that did, and says why once.
func TestCompiledKeepsTheLastGoodPolicy(t *testing.T) {
	var c Compiled
	// Unread, or nothing that compiles yet: what the owner restricts is unknown.
	if p, err := c.Use("", "", errors.New("the store is busy")); p != nil || err == nil || c.Good() {
		t.Fatalf("first read failed: %+v %v %v", p, err, c.Good())
	}
	if p, err := c.Use("d0", `{"version":1,"newer_field":true}`, nil); p != nil || err == nil || c.Good() {
		t.Fatalf("a first policy that does not compile: %+v %v %v", p, err, c.Good())
	}
	good := `{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}`
	p, err := c.Use("d1", good, nil)
	if err != nil || p.For(KindWorker) == nil || !c.Good() {
		t.Fatalf("%+v %v", p, err)
	}
	for i := range 2 {
		kept, err := c.Use("d2", `{"version":1,"newer_field":true}`, nil)
		if kept != p || (err != nil) != (i == 0) {
			t.Fatalf("try %d: %+v %v", i, kept, err)
		}
	}
	if kept, err := c.Use("", "", errors.New("the store is busy")); kept != p || err == nil {
		t.Fatalf("unread: %+v %v", kept, err)
	}
	if cleared, err := c.Use("", "", nil); cleared != nil || err != nil {
		t.Fatalf("no policy: %+v %v", cleared, err)
	}
	// After a clear, a bad one keeps none.
	if none, err := c.Use("d3", `{`, nil); none != nil || err == nil {
		t.Fatalf("bad after none: %+v %v", none, err)
	}
}

// Shut leaves each kind its floor and nothing else, whatever tool there is.
func TestShutLeavesOnlyTheFloor(t *testing.T) {
	shut := Shut()
	for _, kind := range Kinds {
		p := Builtin(kind.Role(), []string{"demo_get_item"}).Under(shut.For(kind))
		for _, name := range floor[kind.Role()] {
			if !allows(p, name, []string{"worker", "assistant", "tooldocs", "tag:write"}, false) {
				t.Errorf("%s: the floor tool %s is gone", kind, name)
			}
		}
		for _, tags := range [][]string{{"assistant", "knowledge", "worker", "tag:read"}, {"extension:shared", "extension:guest", "tag:write"}} {
			if allows(p, "demo_get_item", tags, false) {
				t.Errorf("%s: a tool above the floor runs", kind)
			}
		}
	}
	// It is a policy like any other: it compiles from its canonical form and says nothing of approval.
	again, err := ParseToolPolicy(shut.Canonical())
	if err != nil || string(again.Canonical()) != string(shut.Canonical()) || Builtin(Main, nil).Under(shut.For(KindMain)).Asks("demo", nil) {
		t.Fatalf("%s %v", shut.Canonical(), err)
	}
}

// The owner's eager and lazy go over the kind's table; the floor stays first.
func TestRanksUnderThePolicy(t *testing.T) {
	names := []string{"persona_settings", "knowledge_search", "knowledge_read", "agent_read", "todo_get", "demo_a", "demo_b", "demo_c"}
	tags := func(name string) []string {
		if strings.HasPrefix(name, "demo_") {
			return []string{"source:demo"}
		}
		return nil
	}
	policy := Builtin(Main, nil).Under(&KindPolicy{Eager: []string{"demo_c", "source:demo"},
		Lazy: []string{"knowledge_search", "persona_settings", "demo_b"}})
	ranks, chosen := policy.Ranks(KindMain, names, tags)
	want := map[string]int{"persona_settings": 1, "demo_c": 2, "agent_read": 3, "todo_get": 4, "knowledge_read": 5, "demo_a": 6}
	if !maps.Equal(ranks, want) {
		t.Fatalf("ranks %v, want %v", ranks, want)
	}
	if wantChosen := map[string]bool{"knowledge_search": false, "demo_a": true, "demo_b": false, "demo_c": true}; !maps.Equal(chosen, wantChosen) {
		t.Fatalf("chosen %v", chosen)
	}
	// Without a policy it is CoreRanks.
	if ranks, chosen := Builtin(Main, nil).Ranks(KindMain, names, nil); chosen != nil || !maps.Equal(ranks, CoreRanks(Main, KindMain, names)) {
		t.Fatalf("no policy: %v %v", ranks, chosen)
	}
	body, err := json.Marshal(policy.ReadAccess())
	if err != nil || !strings.Contains(string(body), "demo_c") {
		t.Fatalf("receipts do not bind the policy: %s %v", body, err)
	}
}

func TestBrokeredToolsRequireSourceGrantAndDefaultToLazyAsk(t *testing.T) {
	t.Parallel()
	const tool = "demo_get"
	tags := []string{"mcp", "source:demo", "tag:mcp", "tag:write"}
	labels := func(string) []string { return tags }
	for _, kind := range Kinds {
		p := Builtin(kind.Role(), []string{tool})
		if _, _, ok := p.Select(tool, tags, false); ok {
			t.Errorf("%s discovered source without owner grant", kind)
		}
		p = p.Under(&KindPolicy{Allow: []string{"source:demo"}})
		if _, _, ok := p.Select(tool, tags, false); !ok || !p.Asks(tool, tags) {
			t.Errorf("%s did not grant with default ask", kind)
		}
		if r, c := p.Ranks(kind, []string{tool}, labels); r[tool] != 0 || c[tool] {
			t.Errorf("%s did not defer the tool: %v %v", kind, r, c)
		}
		if p.Asks(tool, []string{"mcp", "source:demo", "tag:read"}) {
			t.Errorf("%s asked for an owner-approved read-only tool", kind)
		}
		if !p.Asks(tool, []string{"mcp", "source:demo"}) {
			t.Errorf("%s skipped approval for an unclassified brokered tool", kind)
		}
		p = p.Under(&KindPolicy{Allow: []string{"source:demo"}, AllowExec: []string{"source:demo"}, Eager: []string{tool}})
		if r, c := p.Ranks(kind, []string{tool}, labels); p.Asks(tool, tags) || r[tool] == 0 || !c[tool] {
			t.Errorf("%s lost the explicit owner override: %v %v", kind, r, c)
		}
	}
}

func TestBrokeredToolExactGrantKeepsItsSourceSiblingsHidden(t *testing.T) {
	t.Parallel()
	const granted, sibling = "demo_get", "demo_delete"
	tags := []string{"mcp", "source:demo", "tag:mcp", "tag:write"}
	p := Builtin(Worker, nil).Under(&KindPolicy{Allow: []string{granted, "tag:mcp"}})
	if _, _, ok := p.Select(granted, tags, false); !ok || !p.Asks(granted, tags) {
		t.Fatal("exact grant did not disclose the named tool with approval")
	}
	if _, _, ok := p.Select(sibling, tags, false); ok {
		t.Fatal("broad tag grant disclosed another tool from the source")
	}
}
