package sessioncap

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/pasteparse"
)

// A derived role is the owner's own variation of one built-in kind ("extends"), given to a new Agent by task_plan or
// a2a_create. Its own lists are read first and its base kind's where they say nothing, under the same floor and
// ceilings. Inheritance is one step, never from main. Nobody hands a new Agent more than they hold (CanSpawnRole), and
// a session whose role the policy no longer defines keeps its floor alone (Gone).

// RoleMeta names a derived role for people.
type RoleMeta struct {
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
}

const (
	maxRoleTitle   = 80
	maxRoleSummary = 200
)

// bases are the built-in kinds a derived role may extend: every one but main.
var bases = []Kind{KindWorker, KindSupervisor, KindAssistant, KindScheduled, KindGuest}

func baseNames() string {
	names := make([]string, len(bases))
	for i, kind := range bases {
		names[i] = string(kind)
	}
	return strings.Join(names, ", ")
}

var derivedRoleID = lazyre.New(`^[a-z][a-z0-9_-]{1,31}$`)

// IsRoleID says name can be a derived role's: not a built-in kind's, nor a word Persona uses itself, nor anything that
// could be a secret.
func IsRoleID(name string) bool {
	return derivedRoleID.MatchString(name) && !slices.Contains(Kinds, Kind(name)) && name != "leader" && name != "work_node" &&
		!pasteparse.SecretValue(name)
}

// Derived is the derived role id as it applies, its own lists over its base kind's; nil when the policy defines none.
func (p *ToolPolicy) Derived(id string) *KindPolicy {
	if p == nil {
		return nil
	}
	if k := p.Roles[Kind(id)]; k == nil || k.Extends == "" {
		return nil
	}
	return p.For(Kind(id))
}

// DerivedIDs are the ids of the derived roles, in order.
func (p ToolPolicy) DerivedIDs() []Kind {
	var out []Kind
	for _, id := range slices.Sorted(maps.Keys(p.Roles)) {
		if k := p.Roles[id]; k != nil && k.Extends != "" {
			out = append(out, id)
		}
	}
	return out
}

// Title is the derived role's name for people, "" when it has none.
func (k *KindPolicy) Title() string {
	if k == nil || k.Meta == nil {
		return ""
	}
	return k.Meta.Title
}

// reach are the selectors a derived role acts with: its own and its base kind's.
func (p ToolPolicy) reach(id Kind) KindPolicy {
	k := orEmpty(p.Roles[id])
	base := orEmpty(p.Roles[k.Extends])
	union := func(a, b []string) []string {
		out := slices.Clone(a)
		for _, s := range b {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out
	}
	return KindPolicy{Allow: union(k.Allow, base.Allow), Deny: union(k.Deny, base.Deny), Ask: union(k.Ask, base.Ask),
		AllowExec: union(k.AllowExec, base.AllowExec)}
}

// checkDerived is what a derived role must be beyond its lists.
func checkDerived(faults *faults, at string, kind Kind, k *KindPolicy) {
	if !IsRoleID(string(kind)) {
		faults.add(fmt.Errorf("tool_policy: roles: %q cannot name a role", safeName(string(kind))), at, "not a usable role id",
			"2 to 32 of a-z, 0-9, '_' and '-', a letter first; not a built-in kind, leader or work_node", "reviewer")
	}
	if !slices.Contains(bases, k.Extends) {
		faults.add(fmt.Errorf("tool_policy: roles.%s.extends: a role extends one of %s", kind, baseNames()), at+".extends",
			"not a kind a role may extend", baseNames(), `"extends": "worker"`)
	}
	if k.Meta == nil {
		return
	}
	for _, f := range []struct {
		name, value string
		most        int
	}{{"title", k.Meta.Title, maxRoleTitle}, {"summary", k.Meta.Summary, maxRoleSummary}} {
		if utf8.RuneCountInString(f.value) > f.most || strings.ContainsFunc(f.value, unicode.IsControl) || pasteparse.SecretValue(f.value) {
			faults.add(fmt.Errorf("tool_policy: roles.%s.meta.%s: one line of at most %d characters, no secret", kind, f.name, f.most),
				at+".meta."+f.name, "too long, more than one line, or a secret", fmt.Sprintf("one line of at most %d characters", f.most), "")
		}
	}
}

// Gone is what applies to a session whose derived role the policy no longer defines for it: its floor alone, so that
// removing or changing a role never widens a session that was given it.
func Gone() *KindPolicy { return &KindPolicy{Deny: []string{"tag:read", "tag:write"}} } // every tool has one of the two

// Effective is what a session may call, by tool name, each with whether a call of it waits for the owner's card.
type Effective map[string]bool

// RoleEscalationRefused begins every refusal of CanSpawnRole.
const RoleEscalationRefused = "role_escalation_refused"

// EscalationError is a refused grant of a role: what it would hand on that the giver does not hold.
type EscalationError struct{ Reason string }

func (e EscalationError) Error() string { return RoleEscalationRefused + ": " + e.Reason }

// rank orders the kinds: an Agent is never given a kind above its giver's.
var rank = map[Kind]int{KindMain: 4, KindAssistant: 3, KindScheduled: 3, KindRoom: 3, KindSupervisor: 2, KindWorker: 1, KindGuest: 0}

// CanSpawnRole says whether a session of kind spawnerBase that may call spawner may start an Agent of kind childBase
// that may call child. Main may give any role but its own. Another may give one whose kind is not above its own, that
// holds no tool it lacks and runs nothing unasked that it must ask about. The child's floor is not counted: it is how
// an Agent reports.
func CanSpawnRole(spawner, child Effective, spawnerBase, childBase Kind) error {
	if childBase == KindMain {
		return EscalationError{"no Agent may be given main's role"}
	}
	if spawnerBase == KindMain {
		return nil
	}
	if rank[childBase] > rank[spawnerBase] {
		return EscalationError{fmt.Sprintf("you are a %s: you may not start an Agent with a %s role", spawnerBase, childBase)}
	}
	var lacked, unasked []string
	for _, name := range slices.Sorted(maps.Keys(child)) {
		if onFloor(childBase.Role(), name) {
			continue
		}
		switch asks, holds := spawner[name]; {
		case !holds:
			lacked = append(lacked, name)
		case asks && !child[name]:
			unasked = append(unasked, name)
		}
	}
	var why []string
	if len(lacked) > 0 {
		why = append(why, "the new Agent could call "+some(lacked)+", which you may not")
	}
	if len(unasked) > 0 {
		why = append(why, "the new Agent would run "+some(unasked)+" without asking the owner, which you must")
	}
	if len(why) > 0 {
		return EscalationError{strings.Join(why, "; ")}
	}
	return nil
}

// some names at most eight of names.
func some(names []string) string {
	if len(names) > 8 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:8], ", "), len(names)-8)
	}
	return strings.Join(names, ", ")
}

// RoleStore reads which derived role a session was born with (db.DB, which writes it with the launch or the link).
type RoleStore interface {
	// AssignedRole is the role the session was born with, "" for none.
	AssignedRole(ctx context.Context, machine, session string) (string, error)
}

// Assignments are the derived roles sessions were born with: what the store holds, and the starts still on their way,
// which are bound before their Agent can call anything.
type Assignments struct {
	store    func() RoleStore // nil: no database
	mu       sync.Mutex
	reserved map[[2]string]string
}

// NewAssignments reads the bindings store holds.
func NewAssignments(store func() RoleStore) *Assignments {
	return &Assignments{store: store, reserved: map[[2]string]string{}}
}

// Reserve binds role to a session that is being started.
func (a *Assignments) Reserve(machine, session, role string) {
	if role == "" || session == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reserved[[2]string{machine, session}] = role
}

// Of is the derived role the session was born with, "" for none.
func (a *Assignments) Of(ctx context.Context, machine, session string) (string, error) {
	if session == "" {
		return "", nil
	}
	a.mu.Lock()
	role := a.reserved[[2]string{machine, session}]
	a.mu.Unlock()
	if role != "" {
		return role, nil
	}
	if st := a.store(); st != nil {
		return st.AssignedRole(ctx, machine, session)
	}
	return "", nil
}
