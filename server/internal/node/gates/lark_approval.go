package gates

import (
	"cmp"
	"context"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// The assistant's skills call HTTP APIs as the user through commands (`<command> METHOD PATH [BODY]`, the
// command gates the hub hands over: plugins' assistant.gate) and through lark-cli. Every Bash
// call of the assistant passes a PreToolUse hook that reads the command (ClassifyLark):
//
//   - a plain command of gated calls, lark-cli calls and output filters: each call goes by its gate's rules (the first
//     match: allow, confirm on the phone first with method, path and body on the card, or deny; none matching is
//     confirmed); lark-cli's by the configured rules and then its own risk level (larkcligate.go). Assistant bypass
//     skips cards only for reads, the bot's documented message shortcuts and calls a configured or per-chat rule
//     allows; every other write still asks.
//   - any other command that names lark-cli or a gate, or whose command name comes from an expansion: confirmed on the
//     phone whole, its calls unread. A call written out in it that a configured rule denies is denied, and a write
//     through a gate whose credentials are at the proxy is refused: it must be its own plain call, so the proxy lets
//     through exactly what the phone confirmed.
//   - anything naming a gate's secret, a process's environ, curl / wget at a gate's API, lark-cli's login, config or
//     profile, or curl flags that would print or redirect the credentials: denied.
//   - anything else: no decision; the usual permission flow applies, including its bypass mode. A script file that
//     runs lark-cli without the command naming it is outside this gate: we do not read scripts.

// grantsFull is why a call let through is not run when the gate proxy already holds as many grants as it keeps.
const grantsFull = "The gate proxy already holds as many confirmed calls not yet sent as it keeps, so this one was not granted and did not run. " +
	"Run the calls already confirmed, or wait ten minutes for them to expire, then try again."

// CheckLark decides for any agent: "allow" / "deny" with the reason to give the model, or "" when the
// command is not the gate's to decide (the usual permission flow). Writes are confirmed on the phone here, so a
// "deny" may carry the user's own words. Claude reaches it through the Bash PreToolUse hook (larkGate), Codex through
// the app-server's command approvals (assistant_codex_approve.go).
func (g *Gate) CheckLark(ctx context.Context, session, cwd, command string, ix proto.Interaction) (string, string, error) {
	// Cwd on the eventual card may be normalized to the conversation's display
	// directory. Keep the actual execution directory separately for the
	// manager's exact-call continuation fingerprint.
	ix.ExecutionCwd = cwd
	deps := g.deps.LarkPolicy
	cfg := deps.Config(ctx)
	if slices.ContainsFunc(cfg.Gates, func(g proto.CommandGate) bool { return g.Auth != nil }) {
		deps.Proxy.Attach() // the proxy goes by this Node's config from now on (a resident node's next connection)
	}
	v := ClassifyLark(command, cfg.Gates, cwd, deps.Risk(cfg))
	if v.Deny != "" {
		return "deny", v.Deny, nil
	}
	if deps.RetiredInbox(session) {
		_, write := g.gateWrite(cfg.Gates, command)
		if write || v.CliWrite || v.Unknown || slices.ContainsFunc(v.Calls, func(c Call) bool { return !LarkRead(c) }) {
			return "deny", i18n.T(i18n.From(ctx), "rpc-errors.retired_inbox"), nil
		}
	}
	if v.Other {
		return g.checkWholeCommand(ctx, session, command, cfg, v, ix)
	}
	// A conversation in a space has its writes confirmed each time: no rule's allow, no "Always allow for this session".
	// Its space is the one its process was started in (assistantLarkEnv notes it, and the gate proxy goes by the same),
	// not the directory the hook says: that is where the model's last `cd` left it. A hook directory in a space
	// (the space's own or one inside it, identity.InSpace) counts too, so a mix-up can only ask more.
	inSpace := deps.Proxy.InSpace(session) || identity.InSpace(cwd)
	bypass := !inSpace && deps.MayBypass(session)
	// ask: the calls to confirm on the phone; covered: those "Always allow for this session" covers; bypassed: those
	// the conversation's bypass lets through. Once let through here, the gate proxy lets each go once (gateproxy.go).
	var ask, covered, bypassed []Call
	for _, c := range v.Calls {
		decision := LarkDecision(cfg, c)
		if decision == "deny" {
			return "deny", "This operation is not allowed by the configuration (" + c.Method + " " + c.Path + ").", nil
		}
		if decision == "allow" && c.DataInQuery && c.Gate >= 0 && c.Gate < len(cfg.Gates) {
			// FirstLark matched the data as a request body, but curl -G sends it in the query with an empty body. A
			// body-scoped allow therefore does not authorize the actual call, especially a direct non-Auth command.
			if rule, ok := FirstLark(cfg.Gates[c.Gate].Rules, c); ok && len(rule.Body) > 0 {
				return "deny", "-G/--get moves the data into the query and leaves an empty request body, so the actual request no longer satisfies a rule that allows by request body.", nil
			}
		}
		// Only a rule-allowed call needs no query-bound grant. A confirmation-required GET needs one too, and a non-Auth
		// script has no proxy backstop. Writes in a space always need confirmation. Refuse every unknown query in those cases
		// rather than confirm different bytes.
		if c.QueryUnknown && (decision != "allow" || inSpace && !LarkRead(c)) {
			return "deny", "The query is only known at run time, so this confirmation cannot be bound to it; write the query directly in the path or the --url-query argument.", nil
		}
		if bypass && decision != "allow" {
			if LarkBypassSafe(c) {
				bypassed = append(bypassed, c)
				continue
			}
			decision = "confirm" // an unconfigured write still requires confirmation
		}
		if decision == "allow" && inSpace && !LarkRead(c) {
			decision = "confirm"
		}
		if decision != "allow" {
			if inSpace || deps.IsAssistant(session) || !deps.Always.Has(session, LarkPattern(c)) {
				ask = append(ask, c)
			} else {
				covered = append(covered, c)
			}
		}
	}
	if len(ask) == 0 {
		if !g.grantGateCalls(cfg, session, proto.LarkLetThrough{}, nil, bypassed, covered) {
			return "deny", grantsFull, nil
		}
		if len(bypassed) > 0 {
			return "allow", "Conversation permission mode allows these classified calls.", nil
		}
		return "allow", "读操作", nil
	}
	ix.Kind, ix.ToolName, ix.Summary = proto.IxPermission, callTitle(cfg.Gates, ask[0]),
		larkSummaryWithContext(cfg.Gates, ask, g.larkCardContexts(ctx, cfg, ask), i18n.From(ctx))
	// The hub remembers these routes for assistant conversations and checks them again on every call.
	ix.AlwaysKeys = nil
	for _, c := range ask {
		if k := "lark:" + LarkPattern(c); !inSpace && !bypass && !slices.Contains(ix.AlwaysKeys, k) {
			ix.AlwaysKeys = append(ix.AlwaysKeys, k)
		}
	}
	remember := ask
	if inSpace || bypass {
		remember = nil // hard boundaries are confirmed each time
	}
	decision, reason, card, err := g.confirmLark(ctx, session, ix, remember, ix.ToolName)
	if decision == "allow" && !g.grantGateCalls(cfg, session, card, ask, bypassed, covered) {
		return "deny", grantsFull, nil
	}
	return decision, reason, err
}

// checkWholeCommand decides a command whose calls ClassifyLark did not read (Verdict.Other). A call in it a configured
// rule denies is denied. A write through a gate whose credentials are at the proxy goes there only as a call read off a
// plain command and let through here: in a command the gate cannot follow it would be refused after the phone said
// yes. Any other write a gate's name shows, and any command Unknown, is confirmed on the phone whole; the rest is the
// usual permission flow's.
func (g *Gate) checkWholeCommand(ctx context.Context, session, command string, cfg proto.AssistantLark, v Verdict, ix proto.Interaction) (string, string, error) {
	for _, c := range v.Seen {
		if LarkDecision(cfg, c) == "deny" {
			return "deny", "This operation is not allowed by the configuration (" + c.Method + " " + c.Path + ").", nil
		}
	}
	for _, gate := range cfg.Gates {
		if _, write := g.gateWrite([]proto.CommandGate{gate}, command); write && gate.Auth != nil {
			return "deny", "A write must be sent as its own `" + gate.Command + " METHOD PATH [BODY]` command: not inside a loop, script or $(…); its output may be piped to jq / head / grep, " +
				"or written to /tmp with -o. That way each write can be confirmed on the phone one by one, and only a confirmed one goes through.", nil
		}
	}
	gate, write := g.gateWrite(cfg.Gates, command)
	if !write && !v.Unknown {
		return "", "", nil
	}
	ix.Kind = proto.IxPermission
	title := wholeCommandTitle(cfg.Gates, v, command, gate, write)
	if title != "" {
		ix.ToolName, ix.Summary = title, "以你的身份在"+title+"上写（命令较复杂，整条显示）\n"+prettyBody(command)
	} else {
		// Nothing in the command names a gate or lark-cli: an expansion names a command (`$A POST /api/…`), which could
		// be anything, the CLI included. Still asked, as the ordinary Bash card it is (#4890).
		ix.ToolName, ix.Summary = cmp.Or(ix.ToolName, "Bash"), prettyBody(command)
	}
	decision, reason, _, err := g.confirmLark(ctx, session, ix, nil, title)
	return decision, reason, err
}

// grantGateCalls lets the calls CheckLark let through for session go once through the gate proxy: those of gates with
// Auth (lark-cli and the others carry their own credentials), asked ones by card, the others by how bypass or "Always
// allow" let them through. false: the proxy already holds as many grants as it keeps, and none of these was granted.
func (g *Gate) grantGateCalls(cfg proto.AssistantLark, session string, card proto.LarkLetThrough, ask, bypassed, covered []Call) bool {
	var grants []GateGrant
	add := func(calls []Call, through proto.LarkLetThrough) {
		for _, c := range calls {
			if c.QueryUnknown {
				continue // rule-allowed calls need no grant; CheckLark refused every confirmation-required unknown query
			}
			if !c.CLI && c.Gate >= 0 && c.Gate < len(cfg.Gates) && cfg.Gates[c.Gate].Auth != nil {
				grants = append(grants, GateGrant{Command: cfg.Gates[c.Gate].Command, Call: c, Through: through})
			}
		}
	}
	add(ask, card)
	add(bypassed, proto.LarkLetThrough{Kind: proto.LarkThroughBypass})
	add(covered, proto.LarkLetThrough{Kind: proto.LarkThroughAlways}) // "Always allow for this session" covers them
	return len(grants) == 0 || g.deps.LarkPolicy.Proxy.Grant(session, grants)
}

// gateWrite: a gated command (or its script) called with a method that is not a read, anywhere in a command.
func (g *Gate) gateWrite(gates []proto.CommandGate, command string) (proto.CommandGate, bool) {
	return g.gateWriteDepth(gates, command, 0)
}

func (g *Gate) gateWriteDepth(gates []proto.CommandGate, command string, depth int) (proto.CommandGate, bool) {
	if depth < 16 {
		if segments, ok := shellcmd.Split(command); ok {
			for _, segment := range segments {
				words := segment.Words
				for len(words) > 0 && IsAssignment(words[0]) {
					words = words[1:]
				}
				words, parsed := UnwrapCommand(words)
				if !parsed {
					continue
				}
				script := ""
				if i := ShellScriptIndex(words); i >= 0 {
					script = words[i]
				}
				if len(words) > 0 && words[0] == "eval" {
					script = strings.Join(words[1:], " ")
				}
				if script != "" {
					if gate, write := g.gateWriteDepth(gates, script, depth+1); write {
						return gate, true
					}
				}
			}
		}
	}
	for _, gate := range gates {
		var names []string
		if gate.Command != "" {
			names = append(names, regexp.QuoteMeta(gate.Command))
		}
		if gate.Script != "" {
			names = append(names, `\S*/`+regexp.QuoteMeta(path.Base(gate.Script)))
		}
		if len(names) == 0 {
			continue
		}
		if g.gateWriteRe(strings.Join(names, "|")).MatchString(command) {
			return gate, true
		}
	}
	return proto.CommandGate{}, false
}

// gateWriteRe matches one of names (an alternation of quoted names) called with a write method.
func (g *Gate) gateWriteRe(names string) *regexp.Regexp {
	if re, ok := g.larkWritePatterns.Load(names); ok {
		return re.(*regexp.Regexp)
	}
	re := regexp.MustCompile("(?i)(^|[\\s;&|(`])(" + names + ")\\s+(POST|PUT|PATCH|DELETE|\"?\\$)")
	g.larkWritePatterns.Store(names, re)
	return re
}

// callTitle is what the phone card names as the place a call acts on.
func callTitle(gates []proto.CommandGate, c Call) string {
	if c.Gate >= 0 && c.Gate < len(gates) && gates[c.Gate].Title != "" {
		return gates[c.Gate].Title
	}
	return "飞书" // lark-cli
}

// wholeCommandTitle is what a whole-command card names as the place the command acts on, from what the command
// shows: the gate it writes through (g, write: gateWrite's), lark-cli named in it, or a gate named in it. "" when it
// shows none of them: the card names no service then (#4890).
func wholeCommandTitle(gates []proto.CommandGate, v Verdict, command string, g proto.CommandGate, write bool) string {
	if write {
		return g.Title
	}
	if v.CliWrite || LarkCLINamed.MatchString(command) {
		return callTitle(gates, Call{Gate: -1})
	}
	if len(v.Unread) > 0 {
		return callTitle(gates, Call{Gate: v.Unread[0]})
	}
	return ""
}

// confirmLark asks the phone after CheckLark has applied the permission mode and action classification.
// Always grants cover routes, not whole commands. title is what the card names as the place it acts on, for the
// reason a refusal gives the model ("" for a card that names none).
// When it allows, card is how: the card, with who answered it, or that "Always allow" covered it (the manager's
// answer says it kept one).
func (g *Gate) confirmLark(ctx context.Context, session string, ix proto.Interaction, ask []Call, title string) (decision, reason string, card proto.LarkLetThrough, err error) {
	deps := g.deps.LarkPolicy
	if ix.ID == "" { // a gated tool's card has none yet: the ledger names the card by it
		ix.ID = deps.NewInteractionID()
	}
	ix.AlwaysScope = proto.AlwaysSaved
	ix.Detachable = deps.CanDetach(session)
	res, ok, err := deps.Ask(ctx, ix)
	if err != nil {
		return "", "", card, err
	}
	if !ok || res.Allow == nil || !*res.Allow {
		msg := res.Message
		if msg == "" && title != "" {
			msg = "The user did not approve this " + title + " write; it was not run."
		} else if msg == "" {
			msg = "The user did not approve running this command; it was not run."
		}
		return "deny", msg, card, nil
	}
	// Assistant conversations consult the hub on every call, including after revocation.
	if res.Always && !deps.IsAssistant(session) {
		for _, c := range ask {
			deps.Always.Remember(session, LarkPattern(c))
		}
	}
	approvalID := ix.ID
	if res.ApprovalID != "" {
		approvalID = res.ApprovalID
	}
	card = proto.LarkLetThrough{Kind: proto.LarkThroughCard, InteractionID: approvalID, AnsweredBy: res.AnsweredBy}
	if res.Remembered { // the manager answered from an "Always allow" it kept: no card was answered for this one
		card = proto.LarkLetThrough{Kind: proto.LarkThroughAlways}
	}
	return "allow", "用户在手机上同意了", card, nil
}
