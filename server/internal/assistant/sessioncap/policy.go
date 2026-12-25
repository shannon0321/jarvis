package sessioncap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// The owner's tool policy (persona_settings tool_policy) is laid over the built-in profiles, per kind of conversation:
// what it may call (allow, deny), what it declares up front (eager, lazy) and what waits for the owner's card before it
// runs (ask, allow_exec). A selector is a tool's name, source:<id> or tag:<label> (its domain or capability tag, read or
// write). The closest selector decides; at one closeness deny, lazy and ask win. The floor is never denied, deferred or
// asked about, and the ceilings (a guest's grant, a work computer, the knowledge store, a supervisor's scope, the
// dispatch rules) stay over whatever it allows.

// ToolPolicy is the policy document.
type ToolPolicy struct {
	Version int                  `json:"version"`
	Roles   map[Kind]*KindPolicy `json:"roles"`
}

// KindPolicy is what the policy says of one kind of conversation, as lists of selectors.
type KindPolicy struct {
	Allow     []string `json:"allow,omitempty"`
	Deny      []string `json:"deny,omitempty"`
	Eager     []string `json:"eager,omitempty"`
	Lazy      []string `json:"lazy,omitempty"`
	Ask       []string `json:"ask,omitempty"`
	AllowExec []string `json:"allow_exec,omitempty"`
}

// The approval a policy gives a call (Approval).
const (
	ApprovalAsk       = "ask"
	ApprovalAllowExec = "allow_exec"
)

// Kinds are the kinds of conversation a policy names.
var Kinds = []Kind{KindMain, KindAssistant, KindScheduled, KindSupervisor, KindWorker, KindGuest}

// Role is the built-in role a conversation of kind k has.
func (k Kind) Role() Role {
	if k == KindScheduled {
		return Assistant
	}
	return Role(k)
}

// For is what p says of kind, nil when nothing.
func (p *ToolPolicy) For(kind Kind) *KindPolicy {
	if p == nil {
		return nil
	}
	return p.Roles[kind]
}

var (
	policyName   = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	policySource = lazyre.New(`^source:[a-z][a-z0-9]{0,15}$`)
	policyTag    = lazyre.New(`^tag:[a-z][a-z0-9_]*(:[a-z0-9_]+)?$`)
)

func (k *KindPolicy) lists() []struct {
	name string
	list *[]string
} {
	return []struct {
		name string
		list *[]string
	}{{"allow", &k.Allow}, {"deny", &k.Deny}, {"eager", &k.Eager}, {"lazy", &k.Lazy}, {"ask", &k.Ask}, {"allow_exec", &k.AllowExec}}
}

// ParseToolPolicy decodes a policy document strictly, repeated selectors and empty entries dropped. {"version":1} with
// no roles restricts nothing.
func ParseToolPolicy(raw []byte) (ToolPolicy, error) {
	var p ToolPolicy
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return ToolPolicy{}, fmt.Errorf("tool_policy: %w", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return ToolPolicy{}, errors.New("tool_policy: one JSON object, nothing after it")
	}
	if p.Version != 1 {
		return ToolPolicy{}, errors.New("tool_policy: version must be 1")
	}
	roles := map[Kind]*KindPolicy{}
	for kind, k := range p.Roles {
		if !slices.Contains(Kinds, kind) {
			return ToolPolicy{}, fmt.Errorf("tool_policy: unknown role %q (roles: main, assistant, scheduled, supervisor, worker, guest)", kind)
		}
		if k == nil {
			continue
		}
		empty := true
		for _, l := range k.lists() {
			var kept []string
			for _, s := range *l.list {
				valid := policyName.MatchString(s) || policySource.MatchString(s) || policyTag.MatchString(s) && !strings.HasPrefix(s, "tag:source:")
				if !valid {
					return ToolPolicy{}, fmt.Errorf("tool_policy: roles.%s.%s: %q is not a tool name, source:<id> or tag:<label>", kind, l.name, s)
				}
				if !slices.Contains(kept, s) {
					kept = append(kept, s)
				}
			}
			*l.list = kept
			empty = empty && kept == nil
		}
		if !empty {
			roles[kind] = k
		}
	}
	p.Roles = roles
	return p, nil
}

// Canonical is the document as it is kept and digested: roles in order, empty lists left out.
func (p ToolPolicy) Canonical() []byte {
	if p.Roles == nil {
		p.Roles = map[Kind]*KindPolicy{}
	}
	b, _ := json.Marshal(p) // strings and string lists only
	return b
}

// CheckTags refuses a tag selector no tool carries: a typo would deny or allow nothing without a word.
func (p ToolPolicy) CheckTags(known func(tag string) bool) error {
	for kind, k := range p.Roles {
		for _, l := range k.lists() {
			for _, s := range *l.list {
				if tag, ok := strings.CutPrefix(s, "tag:"); ok && !known(tag) {
					return fmt.Errorf("tool_policy: roles.%s.%s: no tool is tagged %q", kind, l.name, tag)
				}
			}
		}
	}
	return nil
}

// Selected is one selector of a policy, where it stands.
type Selected struct {
	Kind           Kind
	List, Selector string
}

// Later are the selectors of after that could give a tool no list holds yet more than before did: one newly allowed or
// let run without asking, or no longer denied or asked about, that is a source, a tag or a name no tool has (known).
// What the tools that are listed gain is read off their lists instead.
func Later(before, after ToolPolicy, known func(string) bool) []Selected {
	var out []Selected
	for _, kind := range Kinds {
		b, a := orEmpty(before.For(kind)), orEmpty(after.For(kind))
		for _, c := range []struct {
			list     string
			from, to []string // a selector of from that to lacks widens
		}{{"allow", a.Allow, b.Allow}, {"allow_exec", a.AllowExec, b.AllowExec}, {"deny", b.Deny, a.Deny}, {"ask", b.Ask, a.Ask}} {
			for _, s := range c.from {
				if slices.Contains(c.to, s) || !strings.Contains(s, ":") && known(s) {
					continue
				}
				out = append(out, Selected{kind, c.list, s})
			}
		}
	}
	return out
}

func orEmpty(k *KindPolicy) KindPolicy {
	if k == nil {
		return KindPolicy{}
	}
	return *k
}

// Notes are the selectors that do nothing now: ones naming a floor tool in deny, lazy or ask, which no policy moves,
// and names no tool has (known).
func (p ToolPolicy) Notes(known func(string) bool) (floorImmune, unknown []Selected) {
	for _, kind := range Kinds {
		k := p.For(kind)
		if k == nil {
			continue
		}
		for _, l := range k.lists() {
			for _, s := range *l.list {
				switch {
				case strings.Contains(s, ":"):
				case onFloor(kind.Role(), s) && (l.name == "deny" || l.name == "lazy" || l.name == "ask"):
					floorImmune = append(floorImmune, Selected{kind, l.name, s})
				case !known(s):
					unknown = append(unknown, Selected{kind, l.name, s})
				}
			}
		}
	}
	return floorImmune, unknown
}

// closeness is how closely the closest of selectors names the tool: 3 its name, 2 its source, 1 a tag, 0 not at all.
func closeness(selectors []string, name string, tags []string) int {
	best := 0
	for _, s := range selectors {
		switch {
		case s == name:
			return 3
		case strings.HasPrefix(s, "source:"):
			if slices.Contains(tags, s) {
				best = max(best, 2)
			}
		case strings.HasPrefix(s, "tag:"):
			if slices.Contains(tags, s) || slices.Contains(tags, s[len("tag:"):]) {
				best = max(best, 1)
			}
		}
	}
	return best
}

// said is +1 when the closest selector for name is in yes, -1 when it is in no (which wins a tie), 0 when neither names
// it.
func said(yes, no []string, name string, tags []string) int {
	y, n := closeness(yes, name, tags), closeness(no, name, tags)
	switch {
	case n > 0 && n >= y:
		return -1
	case y > 0:
		return 1
	}
	return 0
}

// eligible: +1 the policy allows name, -1 it denies it, 0 it says nothing.
func (k *KindPolicy) eligible(name string, tags []string) int {
	if k == nil {
		return 0
	}
	return said(k.Allow, k.Deny, name, tags)
}

// disclosed: +1 the policy declares name up front, -1 it keeps it behind persona_call, 0 it says nothing.
func (k *KindPolicy) disclosed(name string, tags []string) int {
	if k == nil {
		return 0
	}
	return said(k.Eager, k.Lazy, name, tags)
}

// Approval is what the policy says of running name: ApprovalAsk, ApprovalAllowExec or "" for nothing.
func (k *KindPolicy) Approval(name string, tags []string) string {
	if k == nil {
		return ""
	}
	switch said(k.AllowExec, k.Ask, name, tags) {
	case -1:
		return ApprovalAsk
	case 1:
		return ApprovalAllowExec
	}
	return ""
}

// Shut is what applies when a stored policy cannot be and none before it is known: every kind of conversation keeps
// only its floor, so nothing runs unrestricted and the owner can still repair it from the main chat.
func Shut() *ToolPolicy {
	p := &ToolPolicy{Version: 1, Roles: map[Kind]*KindPolicy{}}
	for _, kind := range Kinds {
		p.Roles[kind] = &KindPolicy{Deny: []string{"tag:read", "tag:write"}} // every tool has one of the two
	}
	return p
}

// Compiled keeps the policy last compiled from the store: one that no longer decodes keeps the last that did.
type Compiled struct {
	mu     sync.Mutex
	digest string
	policy *ToolPolicy
	good   bool // policy is the store's answer: compiled, or its word that there is none
	failed string
}

// Good says whether the store has ever answered with a policy that compiles, or that there is none: before that, what
// the owner restricts is unknown.
func (c *Compiled) Good() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.good
}

// Use compiles body, named by its digest ("" for no policy); broken is why the store could not say what is in force,
// or keeps what may not be applied. The error is trouble not yet reported; the policy is the last good one.
func (c *Compiled) Use(digest, body string, broken error) (*ToolPolicy, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := broken
	switch {
	case err != nil:
	case body == "":
		c.digest, c.policy, c.good, c.failed = "", nil, true, ""
		return nil, nil
	case digest == c.digest:
		return c.policy, nil
	default:
		var p ToolPolicy
		if p, err = ParseToolPolicy([]byte(body)); err == nil {
			c.digest, c.policy, c.good, c.failed = digest, &p, true, ""
			return c.policy, nil
		}
	}
	if err.Error() == c.failed {
		return c.policy, nil
	}
	c.failed = err.Error()
	return c.policy, err
}
