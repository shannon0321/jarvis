package sessioncap

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

const reviewerDoc = `{"version":1,"roles":{
	"worker":{"allow":["todo_update","demo_write_item"],"lazy":["knowledge_read"],"ask":["todo_update"]},
	"reviewer":{"extends":"worker","deny":["tag:write"],"allow":["source:demo","demo_tool"],"eager":["demo_tool"],
		"meta":{"title":"Read-only reviewer","summary":"Inspects without writing"}}}}`

// A derived role keeps one step of inheritance from a built-in kind that is not main, and every fault of a document is
// named at once without quoting what it carries.
func TestDerivedRolesAreOneStepAndAllFaultsAreNamed(t *testing.T) {
	t.Parallel()
	p := policyOf(t, reviewerDoc)
	if again, err := ParseToolPolicy(p.Canonical()); err != nil || string(again.Canonical()) != string(p.Canonical()) {
		t.Fatalf("not stable: %v", err)
	}
	if ids := p.DerivedIDs(); !slices.Equal(ids, []Kind{"reviewer"}) || p.Derived("reviewer").Title() != "Read-only reviewer" || p.Derived("worker") != nil {
		t.Fatalf("derived roles %v", ids)
	}
	// A role with nothing but its base is a role; a built-in entry with nothing in it is dropped.
	if bare := policyOf(t, `{"version":1,"roles":{"helper":{"extends":"guest"},"worker":{}}}`); string(bare.Canonical()) != `{"version":1,"roles":{"helper":{"extends":"guest"}}}` {
		t.Fatalf("bare role: %s", bare.Canonical())
	}
	for name, doc := range map[string]string{
		"two steps":             `{"version":1,"roles":{"a1":{"extends":"worker"},"b1":{"extends":"a1"}}}`,
		"a cycle":               `{"version":1,"roles":{"a1":{"extends":"b1"},"b1":{"extends":"a1"}}}`,
		"itself":                `{"version":1,"roles":{"a1":{"extends":"a1"}}}`,
		"main":                  `{"version":1,"roles":{"boss":{"extends":"main"}}}`,
		"a built-in that does":  `{"version":1,"roles":{"worker":{"extends":"guest"}}}`,
		"a built-in with meta":  `{"version":1,"roles":{"worker":{"meta":{"title":"x"}}}}`,
		"no base":               `{"version":1,"roles":{"boss":{"deny":["a2a_create"]}}}`,
		"a null role":           `{"version":1,"roles":{"boss":null}}`,
		"an upper case id":      `{"version":1,"roles":{"Boss":{"extends":"worker"}}}`,
		"a one letter id":       `{"version":1,"roles":{"b":{"extends":"worker"}}}`,
		"a long id":             `{"version":1,"roles":{"a23456789012345678901234567890123":{"extends":"worker"}}}`,
		"the leader's word":     `{"version":1,"roles":{"leader":{"extends":"worker"}}}`,
		"the work computers'":   `{"version":1,"roles":{"work_node":{"extends":"worker"}}}`,
		"a long title":          `{"version":1,"roles":{"rv":{"extends":"worker","meta":{"title":"` + strings.Repeat("t", 81) + `"}}}}`,
		"a secret as a title":   `{"version":1,"roles":{"rv":{"extends":"worker","meta":{"title":"sk-demo-000000000000"}}}}`,
		"an unknown meta field": `{"version":1,"roles":{"rv":{"extends":"worker","meta":{"author":"x"}}}}`,
	} {
		if _, err := ParseToolPolicy([]byte(doc)); err == nil || len(assistantwire.ValidationIssues(err)) == 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
	const secret = "sk-demo-000000000000"
	_, err := ParseToolPolicy([]byte(`{"version":2,"roles":{"worker":{"deny":["a b","` + secret + ` x"]},"boss":{},"` + secret + `":{"extends":"worker"}}}`))
	issues := assistantwire.ValidationIssues(err)
	var paths []string
	for _, issue := range issues {
		paths = append(paths, issue.Path)
	}
	want := []string{"$.version", "$.roles.boss", "$.roles.?", "$.roles.worker.deny[0]", "$.roles.worker.deny[1]"}
	if !slices.Equal(paths, want) {
		t.Fatalf("paths %v, want %v", paths, want)
	}
	if body, _ := json.Marshal(issues); strings.Contains(string(body), secret) {
		t.Fatalf("an issue quotes a value: %s", body)
	}
	// Unknown fields are all named, and capped.
	_, err = ParseToolPolicy([]byte(`{"version":1,"extra":1,"roles":{"worker":{"allows":[],"denies":[]}}}`))
	if got := len(assistantwire.ValidationIssues(err)); got != 3 {
		t.Fatalf("unknown fields: %d, %v", got, assistantwire.ValidationIssues(err))
	}
	var many strings.Builder
	for i := range 30 {
		many.WriteString(`"bad name ` + string(rune('a'+i%26)) + `",`)
	}
	_, err = ParseToolPolicy([]byte(`{"version":1,"roles":{"worker":{"deny":[` + strings.TrimSuffix(many.String(), ",") + `]}}}`))
	if got := len(assistantwire.ValidationIssues(err)); got != assistantwire.MaxValidationIssues {
		t.Fatalf("issues are capped: %d", got)
	}
}

// The role's own lists are read first and its base's where they say nothing, under the floor and the ceilings.
func TestDerivedRoleReadsItsOwnListsFirst(t *testing.T) {
	t.Parallel()
	doc := policyOf(t, reviewerDoc)
	role := Builtin(Worker, nil).Under(doc.Derived("reviewer"))
	write := []string{"assistant", "todo", "tag:todo", "tag:write"}
	if allows(role, "todo_update", write, false) {
		t.Error("the role's deny did not hold over the base's allow")
	}
	if !role.Disabled("a2a_send", []string{"a2a", "tag:write"}, false) || allows(role, "a2a_send", []string{"a2a", "tag:write"}, false) {
		t.Error("the role's tag deny left a base tool")
	}
	if !allows(role, "knowledge_read", []string{"knowledge", "tag:read"}, false) {
		t.Error("the base role's tools are gone")
	}
	report := []string{"worker", "supervision:report", "tag:write"}
	if !allows(role, "report_to_supervisor", report, false) || role.Asks("report_to_supervisor", report) {
		t.Error("the floor moved")
	}
	brokered := []string{"mcp", "source:demo", "tag:mcp", "tag:read"}
	if !allows(role, "demo_get_item", brokered, false) || !role.Widens() {
		t.Error("the role's own source grant is not honoured")
	}
	// The base kind's brokered grant holds for the role unless the role denies it.
	named := []string{"mcp", "source:other", "tag:mcp", "tag:write"}
	if allows(role, "demo_write_item", named, false) {
		t.Error("a deny by the role left the base kind's brokered grant")
	}
	if !allows(Builtin(Worker, nil).Under(doc.For(KindWorker)), "demo_write_item", named, false) {
		t.Fatal("the fixture's base grant")
	}
	// On a work computer the ceilings hold.
	if allows(role, "demo_tool", []string{"extension:shared", "tag:write"}, false) == false {
		t.Error("an allow by name beats the role's tag deny")
	}
	ranks, chosen := role.Ranks(KindWorker, []string{"report_to_supervisor", "knowledge_read", "demo_tool"}, func(string) []string { return nil })
	if ranks["demo_tool"] != 2 || ranks["knowledge_read"] != 0 || !chosen["demo_tool"] || chosen["knowledge_read"] {
		t.Errorf("disclosure: %v %v", ranks, chosen)
	}
	body, err := json.Marshal(role.ReadAccess())
	if err != nil || !strings.Contains(string(body), "demo_write_item") {
		t.Fatalf("receipts do not bind the base entry: %s %v", body, err)
	}
	// Asking: the role's word first, the base's where it says nothing.
	asking := policyOf(t, `{"version":1,"roles":{"worker":{"ask":["a2a_send","todo_get"]},"rv":{"extends":"worker","allow_exec":["a2a_send"]}}}`)
	lifted := Builtin(Worker, nil).Under(asking.Derived("rv"))
	if lifted.Asks("a2a_send", nil) || !lifted.Asks("todo_get", nil) {
		t.Error("the role's allow_exec and the base's ask")
	}
}

// A role derived from guest has its own allow lists as its grant, and nothing of a real guest's.
func TestGuestDerivedRoleGrantsOnlyItsAllowList(t *testing.T) {
	t.Parallel()
	doc := policyOf(t, `{"version":1,"roles":{"guest":{"allow":["demo_other"]},"helper":{"extends":"guest","allow":["demo_get_item","knowledge_search"]}}}`)
	p := Builtin(Guest, []string{"demo_get_item", "demo_list_items"}).Under(doc.Derived("helper"))
	ext := []string{"extension:shared", "extension:guest", "tag:write"}
	if !allows(p, "demo_get_item", ext, false) || !allows(p, "knowledge_search", []string{"knowledge", "tag:read"}, false) {
		t.Error("the role's allow list is its grant")
	}
	if allows(p, "demo_list_items", ext, false) || allows(p, "demo_other", ext, false) {
		t.Error("a derived guest was given what its own lists do not name")
	}
	// A real guest keeps the grant it came with.
	real := Builtin(Guest, []string{"demo_list_items"}).Under(doc.For(KindGuest))
	if !allows(real, "demo_list_items", ext, false) || allows(real, "demo_other", ext, false) {
		t.Error("a real guest's grant changed")
	}
}

// A session whose role is gone keeps its floor alone.
func TestGoneRoleKeepsTheFloor(t *testing.T) {
	t.Parallel()
	p := Builtin(Worker, nil).Under(Gone())
	if !allows(p, "report_to_supervisor", []string{"worker", "tag:write"}, false) || allows(p, "knowledge_read", []string{"knowledge", "tag:read"}, false) ||
		allows(p, "demo_get", []string{"mcp", "source:demo", "tag:read"}, false) {
		t.Fatal("the floor alone")
	}
}

func TestCanSpawnRoleNeverHandsOnMore(t *testing.T) {
	t.Parallel()
	spawner := Effective{"a2a_create": false, "knowledge_read": false, "machine_exec": true, "report_to_supervisor": false}
	for name, tc := range map[string]struct {
		child    Effective
		by, kind Kind
		want     []string // what the refusal names; none: allowed
	}{
		"the same":                   {Effective{"knowledge_read": false, "a2a_create": false}, KindWorker, KindWorker, nil},
		"narrower":                   {Effective{"knowledge_read": false}, KindWorker, KindWorker, nil},
		"a guest role":               {Effective{"knowledge_read": false}, KindWorker, KindGuest, nil},
		"the floor is not counted":   {Effective{"report_to_supervisor": false}, KindGuest, KindWorker, []string{"may not start an Agent with a worker role"}},
		"a tool more":                {Effective{"todo_update": false}, KindWorker, KindWorker, []string{"todo_update"}},
		"an approval less":           {Effective{"machine_exec": false}, KindWorker, KindWorker, []string{"machine_exec", "without asking"}},
		"an approval kept":           {Effective{"machine_exec": true}, KindWorker, KindWorker, nil},
		"a supervisor's kind":        {Effective{}, KindWorker, KindSupervisor, []string{"supervisor role"}},
		"an assistant's kind":        {Effective{}, KindWorker, KindAssistant, []string{"assistant role"}},
		"a scheduled kind":           {Effective{}, KindSupervisor, KindScheduled, []string{"scheduled role"}},
		"main's":                     {Effective{}, KindMain, KindMain, []string{"main's role"}},
		"main may give any other":    {Effective{"anything": false}, KindMain, KindAssistant, nil},
		"a supervisor gives workers": {Effective{}, KindSupervisor, KindWorker, nil},
	} {
		err := CanSpawnRole(spawner, tc.child, tc.by, tc.kind)
		var refused EscalationError
		switch {
		case tc.want == nil && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.want == nil:
		case !errors.As(err, &refused) || !strings.HasPrefix(err.Error(), RoleEscalationRefused+": "):
			t.Errorf("%s: %v", name, err)
		default:
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%s: %q lacks %q", name, err, w)
				}
			}
		}
	}
}

type roleStore struct {
	assigned map[[2]string]string
	fail     error
}

func (s *roleStore) AssignedRole(_ context.Context, machine, session string) (string, error) {
	return s.assigned[[2]string{machine, session}], s.fail
}

func TestAssignmentsBindBeforeTheStoreHasTheRow(t *testing.T) {
	t.Parallel()
	st := &roleStore{assigned: map[[2]string]string{{"box", "old"}: "reviewer"}}
	a := NewAssignments(func() RoleStore { return st })
	a.Reserve("box", "starting", "helper")
	a.Reserve("box", "plain", "")
	for session, want := range map[string]string{"starting": "helper", "old": "reviewer", "plain": "", "": ""} {
		if got, err := a.Of(t.Context(), "box", session); err != nil || got != want {
			t.Errorf("%s: %q %v", session, got, err)
		}
	}
	// Without a database the reservation is all there is.
	none := NewAssignments(func() RoleStore { return nil })
	none.Reserve("box", "s", "helper")
	if got, err := none.Of(t.Context(), "box", "s"); got != "helper" || err != nil {
		t.Fatal(got, err)
	}
	st.fail = errors.New("busy")
	if _, err := a.Of(t.Context(), "box", "unreserved"); err == nil {
		t.Fatal("a store that cannot be read is not no role")
	}
}

// A derived role reaches later what it did not before; a new one is compared with its base kind.
func TestLaterComparesADerivedRoleWithWhatItReached(t *testing.T) {
	t.Parallel()
	selectors := func(before, after string) []string {
		var out []string
		for _, s := range Later(policyOf(t, before), policyOf(t, after), func(string) bool { return true }) {
			out = append(out, string(s.Kind)+" "+s.List+" "+s.Selector)
		}
		return out
	}
	const base = `"worker":{"allow":["source:ci"],"deny":["tag:write"]}`
	for _, tc := range []struct {
		before, after string
		want          []string
	}{
		{`{"version":1,"roles":{` + base + `}}`, `{"version":1,"roles":{` + base + `,"rv":{"extends":"worker","deny":["tag:read"]}}}`, nil},
		{`{"version":1,"roles":{` + base + `}}`, `{"version":1,"roles":{` + base + `,"rv":{"extends":"worker","allow":["source:ci","source:demo"]}}}`,
			[]string{"rv allow source:demo"}},
		{`{"version":1,"roles":{"rv":{"extends":"worker","deny":["source:demo"]}}}`, `{"version":1,"roles":{"rv":{"extends":"worker"}}}`,
			[]string{"rv deny source:demo"}},
		{`{"version":1,"roles":{"rv":{"extends":"worker","deny":["source:demo"]}}}`, `{"version":1}`, nil},
	} {
		if got := selectors(tc.before, tc.after); !slices.Equal(got, tc.want) {
			t.Errorf("%s → %s: %v, want %v", tc.before, tc.after, got, tc.want)
		}
	}
	floor, unknown := policyOf(t, `{"version":1,"roles":{"rv":{"extends":"worker","deny":["report_to_supervisor","a2a_creat"]}}}`).
		Notes(func(name string) bool { return name == "report_to_supervisor" })
	if len(floor) != 1 || floor[0].Kind != "rv" || len(unknown) != 1 || unknown[0].Selector != "a2a_creat" {
		t.Errorf("notes: %v %v", floor, unknown)
	}
}
