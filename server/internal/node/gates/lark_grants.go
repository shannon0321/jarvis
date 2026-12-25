package gates

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const gateGrantFor = 10 * time.Minute
const gateGrantsMax = 256

// Grants stores one-use approvals for a resident proxy across Manager connections.
type Grants struct {
	now     func() time.Time
	mu      sync.Mutex
	pending []grant
}

func NewGrants(now func() time.Time) *Grants { return &Grants{now: now} }

type grant struct {
	command, method, path, query string
	body                         any  // the JSON body confirmed, when bodyBound (nil there is JSON null)
	bodyBound                    bool // false: any body (not JSON, cut short, an upload, $… in it)
	until                        time.Time
	// session is the conversation larkCheck decided for, and through how it let the call through: what the ledger says
	// of the write once it has gone out.
	session string
	through proto.LarkLetThrough
}

// GateGrant is one call CheckLark let through, for the gate proxy to let go once: the gate's command, the call, and how
// it was let through (what the proxy tells the manager once the API has taken it, the sent-as-user ledger).
type GateGrant struct {
	Command string
	Call    Call
	Through proto.LarkLetThrough
}

// Issue records a time-limited grant for each call let through for session, all or none. It reports false, and
// records nothing, when they would hold more than gateGrantsMax live grants: a grant the phone confirmed is never
// dropped to make room for another.
func (p *Grants) Issue(session string, grants ...GateGrant) bool {
	until := p.now().Add(gateGrantFor)
	issued := make([]grant, 0, len(grants))
	for _, gg := range grants {
		c := gg.Call
		g := grant{command: gg.Command, method: strings.ToUpper(c.Method), path: c.Path, query: QueryKey(c.Query), until: until,
			session: session, through: gg.Through}
		// $ in it: the shell fills it in when the command runs, so the body sent is not the one on the card.
		if !strings.Contains(c.Body, "$") {
			var v any
			if json.Unmarshal([]byte(c.Body), &v) == nil {
				g.body, g.bodyBound = v, true
			}
		}
		issued = append(issued, g)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked()
	if len(p.pending)+len(issued) > gateGrantsMax {
		return false
	}
	p.pending = append(p.pending, issued...)
	return true
}

func (p *Grants) take(addr ProxyAddress, call Call, body []byte, isJSON bool) (grant, bool) {
	var sent any
	parsed := isJSON && json.Unmarshal(body, &sent) == nil
	query := QueryKey(call.Query)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked()
	for i, g := range p.pending {
		if g.command != addr.Command || g.method != call.Method || g.path != call.Path || g.query != query {
			continue
		}
		if addr.Space && (addr.Session == "" || g.session != addr.Session) {
			continue
		}
		if g.session != "" && addr.Session != "" && g.session != addr.Session {
			continue
		}
		if g.bodyBound && (!parsed || !reflect.DeepEqual(g.body, sent)) {
			continue
		}
		p.pending = slices.Delete(p.pending, i, i+1)
		return g, true
	}
	return grant{}, false
}

func (p *Grants) pruneLocked() {
	now := p.now()
	p.pending = slices.DeleteFunc(p.pending, func(g grant) bool { return now.After(g.until) })
}

// Len returns the number of stored grants before the next expiry sweep.
func (p *Grants) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pending)
}

// ProxyAddress is the authorization scope assigned to one resident proxy URL.
type ProxyAddress struct {
	Command, Session string
	Space            bool
}

type ProxyDecision struct {
	Allowed          bool
	RequiresApproval bool
	Session          string
	Through          proto.LarkLetThrough
}

// Authorize checks the active configuration for every request and consumes a matching grant at most once.
func (p *Grants) Authorize(addr ProxyAddress, cfg proto.AssistantLark, call Call, body []byte, isJSON bool) ProxyDecision {
	decision := ProxyDecision{Session: addr.Session}
	ruleDecision := LarkDecision(cfg, call)
	if ruleDecision == "deny" {
		return decision
	}
	grant, ok := p.take(addr, call, body, isJSON)
	if ok {
		decision.Allowed = true
		if grant.session != "" {
			decision.Session = grant.session
		}
		decision.Through = grant.through
		return decision
	}
	if ruleDecision != "allow" || addr.Space && !LarkRead(call) {
		decision.RequiresApproval = true
		return decision
	}
	decision.Allowed = true
	if rule, ok := FirstLark(cfg.Gates[call.Gate].Rules, call); ok {
		decision.Through = proto.LarkLetThrough{Kind: proto.LarkThroughRule, Rule: &rule}
	}
	return decision
}
