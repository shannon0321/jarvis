package gates

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LarkDecision is the gate's call on one call: its command gate's rules (the user's first, the hub put them there),
// or for a lark-cli command the configured rules and then lark-cli's own risk level (a rule for one:
// `{"method":"CLI","path":"im/+messages-send","action":"allow"}`).
func LarkDecision(cfg proto.AssistantLark, c Call) string {
	if c.CLI && c.Method == "CLI" {
		if action, ok := MatchLark(cfg.Rules, c); ok {
			return action
		}
		if larkCLIReads(c.Risk) {
			return "allow"
		}
		return "confirm"
	}
	if c.CLI { // lark-cli api METHOD PATH: the configured rules, then reads go
		if action, ok := MatchLark(cfg.Rules, c); ok {
			return action
		}
		if c.Method == "GET" || c.Method == "HEAD" {
			return "allow"
		}
		return "confirm"
	}
	if c.Gate < 0 || c.Gate >= len(cfg.Gates) {
		return "confirm"
	}
	return DecideLark(cfg.Gates[c.Gate].Rules, c)
}

// LarkRead: a call that only reads (lark-cli's own read risk or a command it does not have, a GET / HEAD).
func LarkRead(c Call) bool {
	if c.CLI && c.Method == "CLI" {
		return larkCLIReads(c.Risk)
	}
	return c.Method == "GET" || c.Method == "HEAD"
}

// DecideLark: the action for a call, from the rules in order (the first match); none matching is confirmed.

func DecideLark(rules []proto.LarkRule, c Call) string {
	if action, ok := MatchLark(rules, c); ok {
		return action
	}
	return "confirm"
}

// MatchLark is the action of the first rule that matches the call.
func MatchLark(rules []proto.LarkRule, c Call) (string, bool) {
	r, ok := FirstLark(rules, c)
	return r.Action, ok
}

// FirstLark is the first rule that matches the call.
func FirstLark(rules []proto.LarkRule, c Call) (proto.LarkRule, bool) {
	for _, r := range rules {
		if (r.Method == "*" || strings.EqualFold(r.Method, c.Method)) && PathMatches(r.Path, c.Path) && BodyMatches(r.Body, c.Body) {
			return r, true
		}
	}
	return proto.LarkRule{}, false
}

func PathMatches(pattern, path string) bool {
	p := strings.Split(strings.Trim(pattern, "/"), "/")
	s := strings.Split(strings.Trim(path, "/"), "/")
	for i, seg := range p {
		if seg == "**" {
			return true
		}
		if i >= len(s) || (seg != "*" && seg != s[i]) {
			return false
		}
	}
	return len(p) == len(s)
}

func BodyMatches(want map[string]any, body string) bool {
	if len(want) == 0 {
		return true
	}
	var got map[string]any
	if json.Unmarshal([]byte(body), &got) != nil {
		return false
	}
	for k, v := range want {
		if fmt.Sprint(got[k]) != fmt.Sprint(v) {
			return false
		}
	}
	return true
}

// LarkPattern: the call's route with its ids blanked, what "Always allow for this session" remembers.
func LarkPattern(c Call) string {
	segs := strings.Split(strings.Trim(c.Path, "/"), "/")
	for i, s := range segs {
		if strings.ContainsAny(s, "0123456789") || len(s) > 24 {
			segs[i] = "*"
		}
	}
	return c.Method + " /" + strings.Join(segs, "/")
}

// larkBotOutbound are the two message shortcuts documented to send as the app's bot (--as bot). Raw API calls, mail
// and comments cannot claim the bot's exemption by passing --as bot.
var larkBotOutbound = map[string]bool{
	"/im/+messages-send":  true,
	"/im/+messages-reply": true,
}

// larkDeletionWords: an API route that names one deletes or recalls even when it is called with GET or HEAD, as some
// APIs do. lark-cli commands go by lark-cli's own risk level instead.
var larkDeletionWords = []string{"delete", "remove", "trash", "recall"}

// larkHarmlessRead: a read that cannot delete: lark-cli's own read risk level, or a GET / HEAD whose route names no
// deletion.
func larkHarmlessRead(c Call) bool {
	if c.CLI && c.Method == "CLI" {
		return LarkRead(c)
	}
	return LarkRead(c) && !slices.ContainsFunc(larkDeletionWords, func(w string) bool { return strings.Contains(c.Path, w) })
}

// LarkBypassSafe: a call conversation bypass lets through when no configured rule allows it: a read that cannot delete,
// or a message the app's bot sends through one of its documented shortcuts. Every other call is confirmed on the phone.
func LarkBypassSafe(c Call) bool {
	return larkHarmlessRead(c) || c.CLI && c.Method == "CLI" && larkBotOutbound[c.Path] && FlagValue(c.Args, "--as") == "bot"
}

// larkActionLabel is what a phone card says a call does. The card shows the call itself (its method, path and body, or
// lark-cli's command), which tells what it does on the service.
func larkActionLabel(c Call) string {
	if larkHarmlessRead(c) {
		return "读操作"
	}
	return "写操作"
}
